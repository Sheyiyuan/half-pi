module github.com/Sheyiyuan/half-pi/modules/half-pi-hand

go 1.25.0

require (
	github.com/BurntSushi/toml v1.6.0
	github.com/Sheyiyuan/half-pi/modules/gateway-core v0.0.0
	github.com/Sheyiyuan/half-pi/modules/half-pi-core v0.0.0
	golang.org/x/sys v0.44.0
	google.golang.org/grpc v1.79.3
	modernc.org/sqlite v1.53.0
)

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/gorilla/websocket v1.5.3 // indirect
	github.com/hexops/gotextdiff v1.0.3 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/net v0.48.0 // indirect
	golang.org/x/text v0.32.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20251202230838-ff82c1b0f217 // indirect
	google.golang.org/protobuf v1.36.11 // indirect
	modernc.org/libc v1.73.4 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
)

replace (
	github.com/Sheyiyuan/half-pi/modules/gateway-core => ../gateway-core
	github.com/Sheyiyuan/half-pi/modules/half-pi-core => ../half-pi-core
)
