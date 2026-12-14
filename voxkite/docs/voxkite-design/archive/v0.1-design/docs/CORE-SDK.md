# Core SDK / Provider SPI

以下为 Voxkite 拟定契约，须在 G02 冻结为可编译接口；与外部库签名无关。示例省略 imports，完整 DTO 见 `contracts/wire.md`。

```go
type Runtime interface {
    Start(context.Context) error
    Transcribe(context.Context, TranscribeRequest) (Transcript, error)
    NewSession(context.Context, SessionConfig) (Session, error)
    Synthesize(context.Context, SynthesizeRequest) (AudioStream, error)
    Capabilities(context.Context) (Capabilities, error)
    Close() error
}
type Session interface {
    Feed(ctx context.Context, frame AudioFrame) error
    Events() <-chan Event
    Finish(ctx context.Context) (Transcript, error)
    Cancel() error
    Close() error
}
type ASRProvider interface {
    Capabilities() ModelCapabilities
    Load(context.Context, ModelSpec) (ASRModel, error)
}
type ASRModel interface {
    Decode(context.Context, AudioBuffer, DecodeOptions) (SegmentResult, error)
    NewStream(context.Context, DecodeOptions) (ASRStream, error) // unsupported for offline
    Close() error
}
type ASRStream interface {
    Feed(context.Context, AudioBuffer) error
    DecodeAvailable(context.Context) ([]SegmentResult, error)
    Finish(context.Context) (SegmentResult, error)
    Close() error
}
type VADSession interface {
    Process(samples []float32) ([]VADDecision, error)
    Reset() error
    Close() error
}
type Rewriter interface {
    Rewrite(context.Context, RewriteRequest) (RewriteResult, error)
}
type TTSModel interface {
    Synthesize(context.Context, SynthesizeRequest) (AudioStream, error)
    Close() error
}
type AudioStream interface {
    ReadFrame(context.Context) (AudioFrame, error) // io.EOF marks completion
    Format() AudioFormat
    Close() error
}
```

ModelCapabilities：支持语言、offline/true_streaming/simulated_streaming、ITN、context_prompt、timestamps（none/segment/token）、translation、sample rates、voices（TTS）、device 列表。未知一律 false/none，provider 验证后声明。SenseVoice 模型只实现 offline decode；模拟流式由 pipeline 支持。输入 language=auto 是否有效由 provider 确定；不支持的功能返回 ErrUnsupported，而非假装成功。

## 对象所有权与并发

- Runtime Start 后才接受请求，Start 幂等；Close 幂等，拒绝新任务并有界 drain/取消，释放 native 对象。Close 后不可重用；新建 runtime。
- Session 单写入者；并发 Feed/Finish 由锁序列化，取消可并发。Feed 成功表示接收并复制，失败不消费；输入 buffer 由调用者在返回后复用。内部 float32 buffer immutable after handoff。
- Events 单消费者；必须持续读取；只允许丢弃/合并 provisional partial 与可选统计事件，不丢 final/terminal。若消费者超时，关闭会话并返回 ErrSlowConsumer，最终状态可由 Finish/错误获得。事件通道关闭在 terminal 或异常结束后，禁止重复 terminal。
- Finish 可重复调用返回同一最终结果；调用者等待 context 到期仅停止等待，不等于已取消；Cancel 显式取消；Close 取消未完成会话。Session 内 actor 管理状态和事件序号，native decode 不在 actor 中执行。
- model 由 scheduler lease 引用；close/unload 只能发生在 refcount=0，无正在运行的 native 调用。若调用无法取消，结果过期丢弃，Worker watchdog 可杀进程；Embedded 只能等待，不保证强制取消。

## 错误模型

`SpeechError{Code, Message, Retryable, RequestID, Cause}`；日志内部 cause，不透传私密路径。错误码：INVALID_ARGUMENT, UNSUPPORTED, MODEL_NOT_FOUND, MODEL_NOT_READY, RESOURCE_EXHAUSTED, BACKPRESSURE, DEADLINE_EXCEEDED, CANCELED, WORKER_LOST, INTERNAL, UNAUTHENTICATED, FORBIDDEN, SLOW_CONSUMER, UNAVAILABLE。映射见 API。区分语音为空（成功 text=""）和解码失败；任何失败不得自动用空文本掩盖。

## Session 状态

NEW → ACTIVE → DRAINING → COMPLETED；任意非终态可转 CANCELED/FAILED。Finish 停止 Feed、flush、排空 accepted tasks 后产生 completed；cancel 丢弃未提交音频及过期结果；已发 final 保留，不保证返回完整录音。过期事件使用 session generation/task ID 过滤。状态迁移及 error exactly once 要有表驱动测试。

## 文本结构

Transcript 持有 raw_text、normalized_text（可选）、rewritten_text（可选）、selected_text、mode、segments、warnings；`raw_text` 由已提交 segment raw 组装，不可覆盖。时间戳是从会话第一帧开始的样本偏移（segment 范围），非词级对齐；confidence/emotion/language 如无可靠输出必须省略。教学场景强制 raw 模式，不允许服务自动提升 mode。
