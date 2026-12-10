package main

import (
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Item is one radio setting, addressed by one CI-V command. Reading sends Cmd
// and gets Cmd + value back; writing sends Cmd + value. Values are kept as hex
// text exactly as the radio sends them.
// Menu marks SET-menu items (CI-V 1A 05 xxxx): their numbers are specific to
// the IC-7610 firmware, so they are only written when writeMenuItems is on.
type Item struct {
	Key      string
	Label    string
	Cmd      string
	Len      int
	Kind     string
	Pattern  *regexp.Regexp
	Menu     bool
	FreqOnly bool
}

var level = regexp.MustCompile(`^0[0-2][0-9]{2}$`)
var onOff = regexp.MustCompile(`^0[01]$`)
var modIn = regexp.MustCompile(`^0[0-5]$`)

var items = []Item{
	{Key: "mode", Label: "Mode", Cmd: "2600", Len: 3, Kind: "mode", Pattern: regexp.MustCompile(`^(00|01|02|03|04|05|07|08|12|13)0[0-3]0[1-3]$`)},
	{Key: "freq", Label: "Frequency", Cmd: "2500", Len: 5, Kind: "freq", Pattern: regexp.MustCompile(`^[0-9]{10}$`), FreqOnly: true},
	{Key: "filterBw", Label: "Filter width (index)", Cmd: "1A03", Len: 1, Kind: "raw", Pattern: regexp.MustCompile(`^[0-4][0-9]$`)},
	{Key: "rfPower", Label: "RF power", Cmd: "140A", Len: 2, Kind: "level", Pattern: level},
	{Key: "micGain", Label: "Mic gain", Cmd: "140B", Len: 2, Kind: "level", Pattern: level},
	{Key: "comp", Label: "Speech compressor", Cmd: "1644", Len: 1, Kind: "onoff", Pattern: onOff},
	{Key: "compLevel", Label: "Compressor level", Cmd: "140E", Len: 2, Kind: "level", Pattern: level},
	{Key: "agc", Label: "AGC", Cmd: "1612", Len: 1, Kind: "agc", Pattern: regexp.MustCompile(`^0[1-3]$`)},
	{Key: "nb", Label: "Noise blanker", Cmd: "1622", Len: 1, Kind: "onoff", Pattern: onOff},
	{Key: "nr", Label: "Noise reduction", Cmd: "1640", Len: 1, Kind: "onoff", Pattern: onOff},
	{Key: "modOff", Label: "Transmit audio, DATA off", Cmd: "1A050091", Len: 1, Kind: "mod", Pattern: modIn, Menu: true},
	{Key: "modData1", Label: "Transmit audio, DATA1", Cmd: "1A050092", Len: 1, Kind: "mod", Pattern: modIn, Menu: true},
	{Key: "lanLevel", Label: "LAN audio level", Cmd: "1A050090", Len: 2, Kind: "level", Pattern: level, Menu: true},
	{Key: "usbLevel", Label: "USB audio level", Cmd: "1A050089", Len: 2, Kind: "level", Pattern: level, Menu: true},
}

var modeNames = map[string]string{"00": "LSB", "01": "USB", "02": "AM", "03": "CW", "04": "RTTY", "05": "FM", "07": "CW-R", "08": "RTTY-R", "12": "PSK", "13": "PSK-R"}
var modSources = []string{"MIC", "ACC", "MIC + ACC", "USB", "MIC + USB", "LAN"}

func mustHex(s string) []byte {
	b, _ := hex.DecodeString(s)
	return b
}

// group puts dots between thousands, the way the radio's display shows a frequency.
func group(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "." + s[i:]
	}
	return s
}

func freqHz(h string) int64 {
	// 5 BCD bytes, least significant first
	digits := ""
	for i := 4; i >= 0; i-- {
		digits += h[i*2 : i*2+2]
	}
	n, _ := strconv.ParseInt(digits, 10, 64)
	return n
}

func modeText(h string) string {
	m := modeNames[h[0:2]]
	if d := h[2:4]; d != "00" {
		m += "-D" + strings.TrimLeft(d, "0")
	}
	return m
}

// format turns a stored hex value into words.
func (it Item) format(h string) string {
	if !it.Pattern.MatchString(h) {
		return h
	}
	switch it.Kind {
	case "mode":
		data := "DATA off"
		if d := h[2:4]; d != "00" {
			data = "DATA" + strings.TrimLeft(d, "0")
		}
		return fmt.Sprintf("%s, %s, FIL%s", modeNames[h[0:2]], data, strings.TrimLeft(h[4:6], "0"))
	case "freq":
		return group(freqHz(h)) + " Hz"
	case "level":
		n, _ := strconv.Atoi(h)
		return fmt.Sprintf("%d%%", int(math.Round(float64(n)*100/255)))
	case "onoff":
		if h == "01" {
			return "On"
		}
		return "Off"
	case "agc":
		n, _ := strconv.Atoi(h)
		return []string{"", "Fast", "Mid", "Slow"}[n]
	case "mod":
		n, _ := strconv.Atoi(h)
		return modSources[n]
	}
	return h
}

// audioSource says where transmit audio comes from for a set of values.
func audioSource(v map[string]string) string {
	mode := v["mode"]
	if len(mode) != 6 {
		return ""
	}
	key := ""
	switch mode[2:4] {
	case "00":
		key = "modOff"
	case "01":
		key = "modData1"
	}
	h, ok := v[key]
	if !ok || !modIn.MatchString(h) {
		return ""
	}
	n, _ := strconv.Atoi(h)
	return modSources[n]
}

func (r *Radio) readItem(it Item) (string, error) {
	cmd := mustHex(it.Cmd)
	data, err := r.civCmd(cmd, len(cmd))
	if err != nil {
		return "", err
	}
	h := strings.ToUpper(hex.EncodeToString(data))
	if len(data) != it.Len || !it.Pattern.MatchString(h) {
		return "", fmt.Errorf("unexpected value '%s'", h)
	}
	return h, nil
}

func (r *Radio) writeItem(it Item, h string) error {
	body := append(mustHex(it.Cmd), mustHex(h)...)
	_, err := r.civCmd(body, len(body)+1)
	return err
}
