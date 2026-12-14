package dictation

import (
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

func TestExtractCorrections_T28_PositiveAndNegativeBenchmark(t *testing.T) {
	baseTime := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	verifiedTarget := platform.TargetInfo{
		PID:        1001,
		BundleID:   "com.apple.Notes",
		AppName:    "Notes",
		IsEditable: true,
		Verified:   true,
	}

	type positiveCase struct {
		name      string
		delivered string
		edited    string
		wantOrig  string
		wantCorr  string
	}

	positives := []positiveCase{
		{
			name:      "中文专有名词_Voxkite",
			delivered: "今天我们在沃克斯凯特上测试语音输入效果",
			edited:    "今天我们在Voxkite上测试语音输入效果",
			wantOrig:  "沃克斯凯特",
			wantCorr:  "Voxkite",
		},
		{
			name:      "中文音译_Kubernetes",
			delivered: "请把服务部署到库伯内蒂斯集群里面",
			edited:    "请把服务部署到Kubernetes集群里面",
			wantOrig:  "库伯内蒂斯",
			wantCorr:  "Kubernetes",
		},
		{
			name:      "英文拼写_kubernets",
			delivered: "Deploy the service to kubernets cluster today",
			edited:    "Deploy the service to Kubernetes cluster today",
			wantOrig:  "kubernets",
			wantCorr:  "Kubernetes",
		},
		{
			name:      "英文大小写与专有名词_openai",
			delivered: "We use openai protocol for local inference",
			edited:    "We use OpenAI protocol for local inference",
			wantOrig:  "openai",
			wantCorr:  "OpenAI",
		},
		{
			name:      "中文音译_Whisper",
			delivered: "切换到底层的维斯珀识别引擎试试看",
			edited:    "切换到底层的Whisper识别引擎试试看",
			wantOrig:  "维斯珀",
			wantCorr:  "Whisper",
		},
		{
			name:      "英文词边界_postgress",
			delivered: "Connect the worker to postgress database instance",
			edited:    "Connect the worker to PostgreSQL database instance",
			wantOrig:  "postgress",
			wantCorr:  "PostgreSQL",
		},
		{
			name:      "中文专有名词_TensorFlow",
			delivered: "这个模型原本是使用腾飞框架训练的",
			edited:    "这个模型原本是使用TensorFlow框架训练的",
			wantOrig:  "腾飞",
			wantCorr:  "TensorFlow",
		},
		{
			name:      "英文专有名词_tailwindcss",
			delivered: "Use tailwindcss utility classes for desktop components",
			edited:    "Use TailwindCSS utility classes for desktop components",
			wantOrig:  "tailwindcss",
			wantCorr:  "TailwindCSS",
		},
		{
			name:      "中文音译_TypeScript",
			delivered: "前端代码已经全部迁移到太普脚本工程中",
			edited:    "前端代码已经全部迁移到TypeScript工程中",
			wantOrig:  "太普脚本",
			wantCorr:  "TypeScript",
		},
		{
			name:      "英文术语_grcp",
			delivered: "The desktop client talks via grcp streaming",
			edited:    "The desktop client talks via gRPC streaming",
			wantOrig:  "grcp",
			wantCorr:  "gRPC",
		},
		{
			name:      "中文产品名_瓦尔斯",
			delivered: "桌面端底层使用瓦尔斯三代框架构建",
			edited:    "桌面端底层使用Wails框架构建",
			wantOrig:  "瓦尔斯三代",
			wantCorr:  "Wails",
		},
	}

	posMatched := 0
	for _, tc := range positives {
		obs := DeliveryObservation{
			SessionID:     "s1",
			DeliveredText: tc.delivered,
			Target:        verifiedTarget,
			DeliveredAt:   baseTime,
			Window:        DefaultObserveWindow,
		}
		res := ExtractCorrections(obs, verifiedTarget, tc.edited, baseTime.Add(3*time.Second), true)
		if !res.Allowed || len(res.Pairs) != 1 {
			t.Errorf("[正例失败] %s: allowed=%v reason=%s pairs=%+v", tc.name, res.Allowed, res.BlockedReason, res.Pairs)
			continue
		}
		if res.Pairs[0].Original != tc.wantOrig || res.Pairs[0].Corrected != tc.wantCorr {
			t.Errorf("[正例词边界不符] %s: got (%q -> %q), want (%q -> %q)",
				tc.name, res.Pairs[0].Original, res.Pairs[0].Corrected, tc.wantOrig, tc.wantCorr)
			continue
		}
		posMatched++
	}
	if posMatched != len(positives) {
		t.Fatalf("正例召回未达 100%%: %d/%d", posMatched, len(positives))
	}

	type negativeCase struct {
		name       string
		obsTarget  platform.TargetInfo
		currTarget platform.TargetInfo
		delivered  string
		edited     string
		elapsed    time.Duration
		enabled    bool
	}

	secureTarget := platform.TargetInfo{
		PID:           2002,
		BundleID:      "com.apple.Safari",
		AppName:       "Safari",
		ElementRole:   "AXSecureTextField",
		IsSecureField: true,
		Verified:      true,
	}
	unverifiedTarget := platform.TargetInfo{
		PID:      3003,
		BundleID: "com.example.Unknown",
		AppName:  "Unknown",
		Verified: false,
	}
	otherAppTarget := platform.TargetInfo{
		PID:        4004,
		BundleID:   "com.apple.Terminal",
		AppName:    "Terminal",
		IsEditable: true,
		Verified:   true,
	}

	negatives := []negativeCase{
		{
			name:       "负例1_密码框目标",
			obsTarget:  secureTarget,
			currTarget: secureTarget,
			delivered:  "请输入 mypass 密码",
			edited:     "请输入 MyPass 密码",
			elapsed:    2 * time.Second,
			enabled:    true,
		},
		{
			name:       "负例2_未验证目标",
			obsTarget:  unverifiedTarget,
			currTarget: unverifiedTarget,
			delivered:  "deploy to kubernets cluster",
			edited:     "deploy to Kubernetes cluster",
			elapsed:    2 * time.Second,
			enabled:    true,
		},
		{
			name:       "负例3_目标应用切换",
			obsTarget:  verifiedTarget,
			currTarget: otherAppTarget,
			delivered:  "deploy to kubernets cluster",
			edited:     "deploy to Kubernetes cluster",
			elapsed:    2 * time.Second,
			enabled:    true,
		},
		{
			name:       "负例4_超出观察窗口",
			obsTarget:  verifiedTarget,
			currTarget: verifiedTarget,
			delivered:  "deploy to kubernets cluster",
			edited:     "deploy to Kubernetes cluster",
			elapsed:    20 * time.Second,
			enabled:    true,
		},
		{
			name:       "负例5_整句重写",
			obsTarget:  verifiedTarget,
			currTarget: verifiedTarget,
			delivered:  "今天天气真不错我们去公园散步吧",
			edited:     "明天下雨的话我们就改在室内开会讨论项目进度",
			elapsed:    3 * time.Second,
			enabled:    true,
		},
		{
			name:       "负例6_新增整段内容",
			obsTarget:  verifiedTarget,
			currTarget: verifiedTarget,
			delivered:  "会议纪要",
			edited:     "会议纪要：第一部分讨论架构演进，第二部分讨论发布节奏与风险控制策略。",
			elapsed:    3 * time.Second,
			enabled:    true,
		},
		{
			name:       "负例7_删除半句",
			obsTarget:  verifiedTarget,
			currTarget: verifiedTarget,
			delivered:  "请确认需求评审时间，并通知所有后端与前端同学准时参加",
			edited:     "请确认需求评审时间",
			elapsed:    3 * time.Second,
			enabled:    true,
		},
		{
			name:       "负例8_纯标点微调",
			obsTarget:  verifiedTarget,
			currTarget: verifiedTarget,
			delivered:  "你好，今天测试一下语音输入，看看效果。",
			edited:     "你好！今天测试一下语音输入；看看效果！",
			elapsed:    3 * time.Second,
			enabled:    true,
		},
		{
			name:       "负例9_包含APIKey敏感串",
			obsTarget:  verifiedTarget,
			currTarget: verifiedTarget,
			delivered:  "请配置密钥 token_placeholder 到环境变量",
			edited:     "请配置密钥 sk-1234567890abcdefghijklmnop 到环境变量",
			elapsed:    3 * time.Second,
			enabled:    true,
		},
		{
			name:       "负例10_包含BearerToken与密码串",
			obsTarget:  verifiedTarget,
			currTarget: verifiedTarget,
			delivered:  "authorization header is empty_val",
			edited:     "authorization header is Bearer eyJhbGciOiJIUzI1NiJ9",
			elapsed:    3 * time.Second,
			enabled:    true,
		},
		{
			name:       "负例11_包含邮箱或长数字串",
			obsTarget:  verifiedTarget,
			currTarget: verifiedTarget,
			delivered:  "联系我的邮箱 test_mail 获取支持",
			edited:     "联系我的邮箱 alice@example.com 获取支持",
			elapsed:    3 * time.Second,
			enabled:    true,
		},
		{
			name:       "负例12_功能未开启默认关闭",
			obsTarget:  verifiedTarget,
			currTarget: verifiedTarget,
			delivered:  "deploy to kubernets cluster",
			edited:     "deploy to Kubernetes cluster",
			elapsed:    2 * time.Second,
			enabled:    false,
		},
	}

	falseLearned := 0
	for _, tc := range negatives {
		obs := DeliveryObservation{
			SessionID:     "s2",
			DeliveredText: tc.delivered,
			Target:        tc.obsTarget,
			DeliveredAt:   baseTime,
			Window:        DefaultObserveWindow,
		}
		res := ExtractCorrections(obs, tc.currTarget, tc.edited, baseTime.Add(tc.elapsed), tc.enabled)
		if res.Allowed || len(res.Pairs) > 0 {
			falseLearned++
			t.Errorf("[负例误学习] %s: allowed=%v reason=%s pairs=%+v", tc.name, res.Allowed, res.BlockedReason, res.Pairs)
		}
	}
	if falseLearned > 0 {
		t.Fatalf("负面样本误学习率不为 0%%: %d/%d", falseLearned, len(negatives))
	}
	t.Logf("T28 词边界纠错验收: 正例召回 %d/%d (100%%), 负例误学习 %d/%d (0%%)",
		posMatched, len(positives), falseLearned, len(negatives))
}
