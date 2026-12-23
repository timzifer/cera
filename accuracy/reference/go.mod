module github.com/timzifer/cera/accuracy/reference

go 1.27.1

require (
	github.com/gen2brain/go-fitz v1.28.2
	github.com/timzifer/cera v0.0.0
	github.com/timzifer/cera/accuracy v0.0.0
	github.com/timzifer/cera/fonts/cjk v0.0.0
	github.com/timzifer/figure v0.14.1-0.20260929122627-5c067d67d2c9
)

require (
	github.com/andybalholm/brotli v1.3.0 // indirect
	github.com/ebitengine/purego v0.10.1 // indirect
	github.com/go-images/jpeg v0.3.0 // indirect
	github.com/go-images/jpeg2000 v0.14.0 // indirect
	github.com/go-simd/highway v0.0.13 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/jolestar/go-commons-pool/v2 v2.1.2 // indirect
	github.com/klippa-app/go-pdfium v1.21.1 // indirect
	github.com/tannevaled/gobig2 v0.2.0 // indirect
	github.com/tetratelabs/wazero v1.12.0 // indirect
	github.com/timzifer/forma v0.0.0-20261223113917-5940cb605a7e // indirect
	github.com/timzifer/forma/fonts v0.0.0-20261223113917-5940cb605a7e // indirect
	github.com/timzifer/forma/fonts/cjk v0.0.0-20261223113917-5940cb605a7e // indirect
	github.com/timzifer/stilus v0.20.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace (
	github.com/timzifer/cera => ../../
	github.com/timzifer/cera/accuracy => ../
)

replace github.com/timzifer/cera/fonts/cjk => ../../fonts/cjk
