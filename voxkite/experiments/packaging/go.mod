module github.com/ipadroid/voxkite/experiments/packaging

go 1.27.4

require (
	github.com/ipadroid/voxkite v0.0.0-00010101000000-000000000000
	github.com/k2-fsa/sherpa-onnx-go/v2 v2.0.3
)

require (
	github.com/k2-fsa/sherpa-onnx-go-linux/v2 v2.0.3 // indirect
	github.com/k2-fsa/sherpa-onnx-go-macos/v2 v2.0.3 // indirect
	github.com/k2-fsa/sherpa-onnx-go-windows/v2 v2.0.3 // indirect
)

replace github.com/ipadroid/voxkite => ../..
