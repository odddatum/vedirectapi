# vedirectapi

GO code to connect to a BlueSolar MPPT charge conteolle rvia VE.Direct/USB and present values as a REST API

_____

MPPT 75 I 15

has a VE.Direct to USB cable

Run a Go program to query this and present as an API:

1. Install Go if you haven't — https://go.dev/dl/

Check it's working:

go version

2. In the folder containing main.go and go.mod

go mod tidy        # fetches github.com/tarm/serial

3. Change the port name in main.go first — find this line:

portName := "/dev/ttyUSB0"

change to e.g.:

4. Run directly (no build step needed for local testing)

portName := "COM3"

go run .

can view on: http://localhost:5200/mppt/status

Runs on Raspberry Pi Zero W - recompile:

`$env:GOOS="linux"; $env:GOARCH="arm"; $env:GOARM="6"
go build -o vedirect`

Copy it over `scp vedirect pi@raspberrypi.local:~
ssh pi@raspberrypi.local`

`chmod +x vedirect
sudo ./vedirect`

it then comes up as http://192.168.1.134:5200/mppt/status
