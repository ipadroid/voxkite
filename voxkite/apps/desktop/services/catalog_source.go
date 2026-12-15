package services

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
)

const (
	defaultCatalogURL   = "https://120.78.137.202/.well-known/voxkite/catalog-update.json"
	catalogPublisherKey = "21d7b50195cbde5b45750fc82056f4eadfc22f76edb78f5b8fc4059bedd38c6e"
	maxSourceLen        = 2048
)

var (
	errCatalogURL      = errors.New("CATALOG_URL: 请填写不含账号、参数或片段的公网 HTTPS 清单文件地址")
	errCatalogNetwork  = errors.New("CATALOG_NETWORK: 获取清单或签名失败，请检查网络、证书和地址")
	errCatalogInvalid  = errors.New("CATALOG_INVALID: 清单或签名校验未通过，已保留原清单")
	errCatalogRollback = errors.New("CATALOG_ROLLBACK: 清单不能删除或更换已有模型")
	errCatalogStorage  = errors.New("CATALOG_STORAGE: 请检查本机清单目录和可用空间")
	errCatalogBusy     = errors.New("CATALOG_BUSY: 清单正在更新")
	errCatalogManual   = errors.New("CATALOG_MANUAL: 正在使用指定的离线清单")
)

// CatalogSource separates the active snapshot, pending entries and the number
// newly accepted by this request. A refresh never installs or selects models.
type CatalogSource struct {
	URL            string `json:"url"`
	DefaultURL     string `json:"defaultUrl"`
	Active         int    `json:"active"`
	Pending        int    `json:"pending"`
	Added          int    `json:"added"`
	Manual         bool   `json:"manual"`
	CacheRejected  bool   `json:"cacheRejected"`
	External       bool   `json:"external"`
	RestartService bool   `json:"restartService"`
}

func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.Zone() == "" && ip.IsGlobalUnicast() && !ip.IsPrivate() &&
		!netip.MustParsePrefix("100.64.0.0/10").Contains(ip) && !netip.MustParsePrefix("0.0.0.0/8").Contains(ip)
}

func validCatalogURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > maxSourceLen || u.Scheme != "https" || u.Hostname() == "" ||
		u.User != nil || strings.ContainsAny(raw, "?#\\ \t\r\n") || strings.HasSuffix(u.Host, ":") ||
		u.Path == "" || strings.HasSuffix(u.Path, "/") {
		return false
	}
	if port := u.Port(); port != "" {
		p, err := strconv.ParseUint(port, 10, 16)
		if err != nil || p == 0 {
			return false
		}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		return publicAddress(ip)
	}
	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local")
}

// Validate the actual destination after DNS resolution, before connecting.
// The dedicated transport has no proxy, cookie jar, redirect or ambient auth.
var catalogTransport = &http.Transport{
	DialContext: (&net.Dialer{Timeout: 6 * time.Second, ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
		addr, err := netip.ParseAddrPort(address)
		if err != nil || !publicAddress(addr.Addr()) {
			return errCatalogURL
		}
		return nil
	}}).DialContext,
	TLSHandshakeTimeout:    6 * time.Second,
	ResponseHeaderTimeout:  8 * time.Second,
	IdleConnTimeout:        15 * time.Second,
	MaxResponseHeaderBytes: 64 << 10,
}

func fetchCatalogFile(ctx context.Context, client *http.Client, src string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, errCatalogURL
	}
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errCatalogNetwork
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errCatalogNetwork
	}
	if resp.ContentLength > limit {
		return nil, errCatalogInvalid
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, errCatalogNetwork
	}
	if len(data) == 0 || int64(len(data)) > limit {
		return nil, errCatalogInvalid
	}
	return data, nil
}

func (s *ModelService) catalogUpdater() (*catalogUpdater, error) {
	if s.runtime == nil || s.runtime.catalog == nil {
		return nil, errCatalogStorage
	}
	return s.runtime.catalog, nil
}

// GetCatalogSource reads local settings only. Launch and navigation stay offline.
func (s *ModelService) GetCatalogSource() (CatalogSource, error) {
	c, err := s.catalogUpdater()
	if err != nil {
		return CatalogSource{}, err
	}
	state := CatalogSource{URL: defaultCatalogURL, DefaultURL: defaultCatalogURL, Active: c.active.Count(),
		Pending: int(c.pending.Load()), Manual: c.manual, CacheRejected: c.rejected.Load()}
	s.runtime.mu.RLock()
	state.External = s.runtime.snapshot.Ownership == OwnershipExternal
	state.RestartService = state.Active > 0 && s.runtime.snapshot.Ownership == OwnershipManaged &&
		s.runtime.managedCatalogPath != s.runtime.cfg.CatalogPath
	s.runtime.mu.RUnlock()
	if c.manual {
		return state, nil
	}
	data, err := readCatalogFile(filepath.Join(c.dir, "source"), maxSourceLen)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, errCatalogStorage
	}
	if len(data) > 0 {
		if !validCatalogURL(string(data)) {
			return state, errCatalogURL
		}
		state.URL = string(data)
	}
	return state, nil
}

// SaveCatalogSource saves an explicit address without fetching it. Empty
// restores the compiled default rather than freezing today's default in prefs.
func (s *ModelService) SaveCatalogSource(raw string) (CatalogSource, error) {
	c, err := s.catalogUpdater()
	if err != nil {
		return CatalogSource{}, err
	}
	if c.manual {
		return CatalogSource{}, errCatalogManual
	}
	if !c.busy.TryLock() {
		return CatalogSource{}, errCatalogBusy
	}
	defer c.busy.Unlock()
	raw = strings.TrimSpace(raw)
	if raw != "" && !validCatalogURL(raw) {
		return CatalogSource{}, errCatalogURL
	}
	if raw == defaultCatalogURL {
		raw = ""
	}
	if os.MkdirAll(c.dir, 0700) != nil || writeFileAtomic(filepath.Join(c.dir, "source"), []byte(raw), 0600) != nil {
		return CatalogSource{}, errCatalogStorage
	}
	return s.GetCatalogSource()
}

// RefreshCatalog runs only on explicit request. No external or managed process
// is restarted. The next launch re-verifies the cache against the bundled base.
func (s *ModelService) RefreshCatalog(ctx context.Context) (CatalogSource, error) {
	c, err := s.catalogUpdater()
	if err != nil {
		return CatalogSource{}, err
	}
	if c.manual {
		return CatalogSource{}, errCatalogManual
	}
	if !c.busy.TryLock() {
		return CatalogSource{}, errCatalogBusy
	}
	defer c.busy.Unlock()
	state, err := s.GetCatalogSource()
	if err != nil {
		return state, err
	}
	if !validCatalogURL(state.URL) {
		return state, errCatalogURL
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	client := &http.Client{Transport: c.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	raw, err := fetchCatalogFile(ctx, client, state.URL, model.MaxCatalogUpdateBytes)
	if err != nil {
		return state, err
	}
	sig, err := fetchCatalogFile(ctx, client, state.URL+".sig", model.MaxCatalogSignatureBytes)
	if err != nil {
		return state, err
	}
	added, err := c.stage(ctx, signedCatalog{Data: raw, Signature: sig})
	if err != nil {
		return state, err
	}
	state.Added = added
	state.Pending = int(c.pending.Load())
	state.CacheRejected = c.rejected.Load()
	return state, nil
}
