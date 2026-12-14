# 测试、CI 与验收

层次：纯 Go unit（audio/segmenter/state/scheduler/normalizer）、contract suite（mock Runtime、Embedded、Worker fake child、Remote httptest）、native integration（显式 build tag、固定模型 checksum）、平台 smoke、benchmark、故障注入/长时间运行。mock provider 返回确定性 transcript 与时间戳，不作为真实准确率数据。使用 fake clock 测 idle/timeout/backoff，不用大量 sleep。

建议命令（待 G01 建立 Makefile）：

```bash
make fmt-check
make test             # CGO_ENABLED=0 go test ./...
make race             # CGO_ENABLED=1 go test -race ./...（非 native）
make vet
make test-contract
make test-native      # -tags native; 需要固定模型/平台
make build-native
make bench            # 生成 JSON + CSV，不伪造硬件数据
```

CI：Linux amd64 纯 Go + race；macOS amd64 真实 runner 或用户本机手工 gate；macOS arm64、Linux arm64、Windows amd64 在拥有 runner 和 native lib 后启用。不能用 Rosetta/ARM 或 Linux benchmark 代替 Intel Mac 原生验收。CGO 交叉编译不当作真实平台验证。

测试集合：
- 音频 fuzz：WAV/parser/IPC framing/WS controls，限制内存，offset monotonic，随机拆包不改变输出。
- Session: Finish 重入、并发 Cancel、feed after terminal、slow consumer、队列满、partial replacement、terminal exactly once；1000 轮 fake session 无 goroutine/FD 持续增长。
- Model：校验、并发 load、active lease unload、原子安装、恶意归档、disk full。
- Worker：异常退出、hang、read/write 短帧、stderr flood、重启退避、graceful close、pending 全部完成。
- API：multipart limits、模型不支持、HTTP text/json、WS ticket、event order、断连、TLS/auth；client CGO=0。
- Cleanup：raw 不变、数字/否定/路径保护、词典冲突、失败回退、未经授权不联网；TTS 人工发音回归。

每阶段 evidence 要记录：git commit、go version、GOOS/GOARCH、native lib/model SHA、命令、真实退出码与结果、fixture 来源、known issues。Gate 失败不能标 DONE；允许下游 mock 研发但不发布 native 功能。
