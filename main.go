package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/tarm/serial"
)

// ── Domain types ──────────────────────────────────────────────────────────────

type ChargerState int

const (
	StateOff             ChargerState = 0
	StateLowPower        ChargerState = 1
	StateFault           ChargerState = 2
	StateBulk            ChargerState = 3
	StateAbsorption      ChargerState = 4
	StateFloat           ChargerState = 5
	StateStorage         ChargerState = 6
	StateEqualize        ChargerState = 7
	StateInverting       ChargerState = 9
	StatePowerSupply     ChargerState = 11
	StateStartingUp      ChargerState = 245
	StateRepeatedAbsorb  ChargerState = 247
	StateAutoEqualize    ChargerState = 248
	StateBatterySafe     ChargerState = 249
	StateExternalControl ChargerState = 252
)

func (s ChargerState) String() string {
	names := map[ChargerState]string{
		StateOff: "Off", StateLowPower: "LowPower", StateFault: "Fault",
		StateBulk: "Bulk", StateAbsorption: "Absorption", StateFloat: "Float",
		StateStorage: "Storage", StateEqualize: "Equalize", StateInverting: "Inverting",
		StatePowerSupply: "PowerSupply", StateStartingUp: "StartingUp",
		StateRepeatedAbsorb: "RepeatedAbsorb", StateAutoEqualize: "AutoEqualize",
		StateBatterySafe: "BatterySafe", StateExternalControl: "ExternalControl",
	}
	if name, ok := names[s]; ok {
		return name
	}
	return fmt.Sprintf("Unknown(%d)", int(s))
}

func (s ChargerState) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.String())
}

type MpptData struct {
	// Identity
	ProductID    string `json:"productId"`
	SerialNumber string `json:"serialNumber"`
	Firmware     string `json:"firmware"`

	// Real-time (converted to V, A, W)
	BatteryVoltage float64 `json:"batteryVoltage"` // mV → V
	BatteryCurrent float64 `json:"batteryCurrent"` // mA → A
	PanelVoltage   float64 `json:"panelVoltage"`   // mV → V
	PanelPower     int     `json:"panelPower"`     // W
	LoadCurrent    float64 `json:"loadCurrent"`    // mA → A

	// Status
	ChargerState ChargerState `json:"chargerState"`
	ErrorCode    int          `json:"errorCode"`
	LoadOn       bool         `json:"loadOn"`
	RelayOn      bool         `json:"relayOn"`

	// History
	YieldTotal     float64 `json:"yieldTotalKwh"`   // 0.01 kWh units → kWh
	YieldToday     float64 `json:"yieldTodayWh"`    // 10 Wh units → Wh
	MaxPowerToday  int     `json:"maxPowerTodayW"`
	YieldYesterday float64 `json:"yieldYesterdayWh"`
	MaxPowerYest   int     `json:"maxPowerYesterdayW"`

	// Derived
	BatteryPower float64 `json:"batteryPower"` // V * A

	Timestamp time.Time `json:"timestamp"`
}

// ── Thread-safe data store ────────────────────────────────────────────────────

type DataStore struct {
	ptr atomic.Pointer[MpptData]
}

func (s *DataStore) Update(d *MpptData) { s.ptr.Store(d) }
func (s *DataStore) Latest() *MpptData  { return s.ptr.Load() }

// ── VE.Direct parser ──────────────────────────────────────────────────────────

type VeDirectMonitor struct {
	portName string
	store    *DataStore

	mu   sync.Mutex
	port *serial.Port
}

func NewMonitor(portName string, store *DataStore) *VeDirectMonitor {
	return &VeDirectMonitor{portName: portName, store: store}
}

func (m *VeDirectMonitor) Start() error {
	cfg := &serial.Config{
		Name:        m.portName,
		Baud:        19200,
		ReadTimeout: 3 * time.Second,
	}
	port, err := serial.OpenPort(cfg)
	if err != nil {
		return fmt.Errorf("open serial port %s: %w", m.portName, err)
	}
	m.mu.Lock()
	m.port = port
	m.mu.Unlock()

	go m.readLoop(port)
	return nil
}

func (m *VeDirectMonitor) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.port != nil {
		m.port.Close()
		m.port = nil
	}
}

func (m *VeDirectMonitor) readLoop(port *serial.Port) {
	buf := make([]byte, 256)

	var lineBuf strings.Builder
	block := make(map[string]string, 22)

	// Contains EVERY byte received in the current VE.Direct frame,
	// including CR, LF and the checksum byte.
	var rawBuf []byte

	for {
		n, err := port.Read(buf)
		if err != nil {
			log.Printf("serial read error: %v", err)
			time.Sleep(time.Second)
			continue
		}

		for _, b := range buf[:n] {

			// Keep every byte for checksum calculation.
			rawBuf = append(rawBuf, b)

			// CR is part of the frame/checksum, but isn't useful
			// when parsing the text field.
			if b == '\r' {
				continue
			}

			if b == '\n' {
				line := lineBuf.String()
				lineBuf.Reset()

				tab := strings.IndexByte(line, '\t')

				if tab >= 0 {
					name := line[:tab]
					value := line[tab+1:]

					if name == "Checksum" {
						// rawBuf contains the complete frame,
						// including the checksum byte and final LF.

						var sum byte

						for _, c := range rawBuf {
							sum += c
						}

						if sum == 0 {
							data := parseBlock(block)
							m.store.Update(data)

							log.Printf(
								"VE.Direct frame OK: PID=%s V=%s I=%s",
								block["PID"],
								block["V"],
								block["I"],
							)
						} else {
							log.Printf(
								"VE.Direct checksum mismatch: sum=%d (0x%02X), frame length=%d",
								sum,
								sum,
								len(rawBuf),
							)
						}

						// Start a completely new frame.
						rawBuf = nil
						clear(block)

					} else {
						block[name] = value
					}
				}

			} else {
				lineBuf.WriteByte(b)
			}
		}
	}
}

func parseBlock(fields map[string]string) *MpptData {
	battV := getFloat(fields, "V") / 1000.0
	battA := getFloat(fields, "I") / 1000.0

	cs := ChargerState(getInt(fields, "CS"))

	return &MpptData{
		ProductID:    fields["PID"],
		SerialNumber: fields["SER#"],
		Firmware:     fields["FW"],

		BatteryVoltage: battV,
		BatteryCurrent: battA,
		PanelVoltage:   getFloat(fields, "VPV") / 1000.0,
		PanelPower:     getInt(fields, "PPV"),
		LoadCurrent:    getFloat(fields, "IL") / 1000.0,

		ChargerState: cs,
		ErrorCode:    getInt(fields, "ERR"),
		LoadOn:       strings.EqualFold(fields["LOAD"], "on"),
		RelayOn:      strings.EqualFold(fields["Relay"], "on"),

		YieldTotal:     float64(getInt(fields, "H19")) * 0.01,
		YieldToday:     float64(getInt(fields, "H20")) * 10,
		MaxPowerToday:  getInt(fields, "H21"),
		YieldYesterday: float64(getInt(fields, "H22")) * 10,
		MaxPowerYest:   getInt(fields, "H23"),

		BatteryPower: round2(battV * battA),
		Timestamp:    time.Now().UTC(),
	}
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func getFloat(f map[string]string, key string) float64 {
	if v, ok := f[key]; ok {
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			return n
		}
	}
	return 0
}

func getInt(f map[string]string, key string) int {
	if v, ok := f[key]; ok {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return 0
}

func round2(v float64) float64 {
	return float64(int(v*100+0.5)) / 100
}

// suppress unused import warning for unsafe (used implicitly by atomic.Pointer)
var _ = unsafe.Sizeof(0)

// ── HTTP handlers ─────────────────────────────────────────────────────────────

func handleFull(store *DataStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := store.Latest()
		if data == nil {
			http.Error(w, `{"error":"no data yet"}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(data)
	}
}

func handleStatus(store *DataStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := store.Latest()
		if data == nil {
			http.Error(w, `{"error":"no data yet"}`, http.StatusServiceUnavailable)
			return
		}
		summary := map[string]any{
			"state":        data.ChargerState.String(),
			"batteryV":     data.BatteryVoltage,
			"batteryA":     data.BatteryCurrent,
			"panelW":       data.PanelPower,
			"yieldTodayWh": data.YieldToday,
			"error":        data.ErrorCode,
			"timestamp":    data.Timestamp,
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(summary)
	}
}

// ── Main ──────────────────────────────────────────────────────────────────────

func main() {
	portName := "/dev/ttyUSB0" // change to COM3 etc. on Windows
	//portName := "COM5" // 
	listenAddr := ":5200"

	store := &DataStore{}
	monitor := NewMonitor(portName, store)

	log.Printf("Opening VE.Direct port %s", portName)
	if err := monitor.Start(); err != nil {
		log.Fatalf("Failed to start monitor: %v", err)
	}
	defer monitor.Stop()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /mppt", handleFull(store))
	mux.HandleFunc("GET /mppt/status", handleStatus(store))

	log.Printf("Listening on %s", listenAddr)
	if err := http.ListenAndServe(listenAddr, mux); err != nil {
		log.Fatalf("HTTP server error: %v", err)
	}
}
