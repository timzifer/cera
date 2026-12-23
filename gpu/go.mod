module github.com/timzifer/cera/gpu

go 1.27.1

require (
	github.com/gogpu/wgpu v0.34.14
	github.com/timzifer/cera v0.0.0
	github.com/timzifer/stilus v0.20.0
	github.com/timzifer/stilus/gpu v0.8.1
)

require (
	github.com/andybalholm/brotli v1.3.0 // indirect
	github.com/go-images/jpeg v0.3.0 // indirect
	github.com/go-images/jpeg2000 v0.14.0 // indirect
	github.com/go-opentype/fonts v0.14.0 // indirect
	github.com/go-opentype/opentype v0.16.0 // indirect
	github.com/go-simd/highway v0.0.13 // indirect
	github.com/go-webgpu/goffi v0.6.8 // indirect
	github.com/go-webgpu/webgpu v0.5.5 // indirect
	github.com/gogpu/gpucontext v0.32.0 // indirect
	github.com/gogpu/gputypes v0.8.2 // indirect
	github.com/gogpu/naga v0.21.10 // indirect
	github.com/tannevaled/gobig2 v0.2.0 // indirect
	github.com/timzifer/forma v0.0.0-20261223102410-4ab42bfdae94 // indirect
	golang.org/x/sys v0.47.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

// The GPU surface builds against the cera next to it (ADR 0011).
replace github.com/timzifer/cera => ../
