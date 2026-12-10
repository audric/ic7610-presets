package main

// Icom network (LAN) control protocol: login on the control port, then a CI-V
// stream on a second port. Packet layout follows the wfview project's description.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"strconv"
	"strings"
	"time"
)

const clientName = "ic7610-go"

var le = binary.LittleEndian
var be = binary.BigEndian

// Icom's fixed scrambling of user name and password in the login packet.
var passTable = [95]byte{
	0x47, 0x5D, 0x4C, 0x42, 0x66, 0x20, 0x23, 0x46, 0x4E, 0x57, 0x45, 0x3D, 0x67, 0x76, 0x60, 0x41, 0x62, 0x39, 0x59, 0x2D, 0x68, 0x7E,
	0x7C, 0x65, 0x7D, 0x49, 0x29, 0x72, 0x73, 0x78, 0x21, 0x6E, 0x5A, 0x5E, 0x4A, 0x3E, 0x71, 0x2C, 0x2A, 0x54, 0x3C, 0x3A, 0x63, 0x4F,
	0x43, 0x75, 0x27, 0x79, 0x5B, 0x35, 0x70, 0x48, 0x6B, 0x56, 0x6F, 0x34, 0x32, 0x6C, 0x30, 0x61, 0x6D, 0x7B, 0x2F, 0x4B, 0x64, 0x38,
	0x2B, 0x2E, 0x50, 0x40, 0x3F, 0x55, 0x33, 0x37, 0x25, 0x77, 0x24, 0x26, 0x74, 0x6A, 0x28, 0x53, 0x4D, 0x69, 0x22, 0x5C, 0x44, 0x31,
	0x36, 0x58, 0x3B, 0x7A, 0x51, 0x5F, 0x52,
}

func encodeLogin(s string) []byte {
	out := make([]byte, 16)
	for i := 0; i < len(s) && i < 16; i++ {
		p := int(s[i]) + i
		if p > 126 {
			p = 32 + p%127
		}
		if p < 32 {
			p = 32
		}
		out[i] = passTable[p-32]
	}
	return out
}

type packet struct {
	s    *stream
	data []byte
}

type stream struct {
	name      string
	conn      *net.UDPConn
	raddr     *net.UDPAddr
	localPort int
	myID      uint32
	remoteID  uint32
	seq       uint16
	pingSeq   uint16
	sent      map[uint16][]byte
	gotHere   bool
	gotReady  bool
	up        bool
	lastIdle  time.Time
	lastPing  time.Time
}

type civFrame struct {
	dst, src byte
	body     []byte
}

// Radio is one open session with the transceiver.
// allowBusy makes Connect ask for the control stream even when the radio says
// another program holds its network connection.
var allowBusy bool

type Radio struct {
	Name     string
	CivAddr  byte
	BusyWith string // the other program the radio reported, if any

	host    net.IP
	rx      chan packet
	done    chan struct{}
	streams []*stream
	ctl     *stream
	civ     *stream
	start   time.Time

	authSeq   uint16
	tokReq    uint16
	token     [4]byte
	loginResp []byte
	caps      []byte
	connInfo  []byte
	status    []byte

	civSeq uint16
	civBuf []byte
	frames []civFrame
}

func (r *Radio) newStream(name string) (*stream, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil, err
	}
	s := &stream{
		name:      name,
		conn:      conn,
		localPort: conn.LocalAddr().(*net.UDPAddr).Port,
		myID:      uint32(rand.Int31n(0x7FFF0000) + 0x10000),
		seq:       1,
		sent:      map[uint16][]byte{},
	}
	r.streams = append(r.streams, s)
	go func() {
		buf := make([]byte, 8192)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				// Windows reports ICMP "port unreachable" here; keep listening.
				select {
				case <-r.done:
					return
				case <-time.After(10 * time.Millisecond):
				}
				continue
			}
			if !from.IP.Equal(r.host) {
				continue
			}
			d := make([]byte, n)
			copy(d, buf[:n])
			select {
			case r.rx <- packet{s, d}:
			case <-r.done:
				return
			}
		}
	}()
	return s, nil
}

func (s *stream) send(b []byte) {
	if s.raddr != nil {
		s.conn.WriteToUDP(b, s.raddr)
	}
}

func (s *stream) newPacket(n int) []byte {
	b := make([]byte, n)
	le.PutUint32(b[0:], uint32(n))
	le.PutUint32(b[8:], s.myID)
	le.PutUint32(b[12:], s.remoteID)
	return b
}

func (s *stream) sendControl(typ, seq uint16) {
	b := s.newPacket(0x10)
	le.PutUint16(b[4:], typ)
	le.PutUint16(b[6:], seq)
	s.send(b)
}

func (s *stream) sendTracked(b []byte) {
	seq := s.seq
	le.PutUint16(b[6:], seq)
	s.sent[seq] = b
	delete(s.sent, seq-400)
	s.seq++
	s.send(b)
}

func (s *stream) resend(seq uint16) {
	if b, ok := s.sent[seq]; ok {
		s.send(b)
	} else {
		s.sendControl(0, seq)
	}
}

func (r *Radio) receive(s *stream, p []byte) {
	n := len(p)
	if n < 0x10 {
		return
	}
	typ := le.Uint16(p[4:])
	switch {
	case typ == 4 && n == 0x10:
		s.remoteID = le.Uint32(p[8:])
		s.gotHere = true
		return
	case typ == 6 && n == 0x10:
		s.gotReady = true
		return
	case typ == 5:
		return
	case typ == 7 && n == 0x15:
		if p[0x10] == 0 {
			// The radio pings us: answer with the same sequence number and time.
			b := s.newPacket(0x15)
			le.PutUint16(b[4:], 7)
			copy(b[6:8], p[6:8])
			b[0x10] = 1
			copy(b[0x11:0x15], p[0x11:0x15])
			s.send(b)
		} else {
			s.pingSeq++
		}
		return
	case typ == 1:
		// The radio asks for packets it missed.
		if n == 0x10 {
			s.resend(le.Uint16(p[6:]))
		} else {
			for o := 0x10; o+1 < n; o += 2 {
				s.resend(le.Uint16(p[o:]))
			}
		}
		return
	}
	if typ != 0 || n <= 0x10 {
		return
	}

	if s == r.ctl {
		switch {
		case n == 0x60:
			r.loginResp = p
		case n == 0x50:
			r.status = p
		case n == 0x90:
			r.connInfo = p
		case n >= 0xA8 && (n-0x42)%0x66 == 0:
			r.caps = p
		}
		return
	}
	// CI-V stream: 0x15 byte header, then raw CI-V bytes.
	if s == r.civ && n > 0x15 && p[0x10] == 0xC1 {
		dl := int(le.Uint16(p[0x11:]))
		if dl > n-0x15 {
			dl = n - 0x15
		}
		r.civBuf = append(r.civBuf, p[0x15:0x15+dl]...)
		for {
			end := bytes.IndexByte(r.civBuf, 0xFD)
			if end < 0 {
				break
			}
			raw := r.civBuf[:end]
			r.civBuf = r.civBuf[end+1:]
			st := 0
			for st < len(raw) && raw[st] == 0xFE {
				st++
			}
			if len(raw)-st >= 3 {
				body := make([]byte, len(raw)-st-2)
				copy(body, raw[st+2:])
				r.frames = append(r.frames, civFrame{raw[st], raw[st+1], body})
			}
		}
	}
}

// pump services every open stream for up to d, or until the condition holds.
func (r *Radio) pump(d time.Duration, until func() bool) bool {
	deadline := time.Now().Add(d)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case p := <-r.rx:
			r.receive(p.s, p.data)
		case <-tick.C:
		}
		now := time.Now()
		for _, s := range r.streams {
			if !s.up {
				continue
			}
			if now.Sub(s.lastIdle) >= 100*time.Millisecond {
				s.sendTracked(s.newPacket(0x10))
				s.lastIdle = now
			}
			if now.Sub(s.lastPing) >= 500*time.Millisecond {
				b := s.newPacket(0x15)
				le.PutUint16(b[4:], 7)
				le.PutUint16(b[6:], s.pingSeq)
				le.PutUint32(b[0x11:], uint32(now.Sub(r.start).Milliseconds()))
				s.send(b)
				s.lastPing = now
			}
		}
		if until != nil && until() {
			return true
		}
		if !now.Before(deadline) {
			return false
		}
	}
}

func (r *Radio) openStream(s *stream, what string) error {
	for i := 0; i < 8 && !s.gotHere; i++ {
		s.sendControl(3, 0)
		r.pump(500*time.Millisecond, func() bool { return s.gotHere })
	}
	if !s.gotHere {
		return fmt.Errorf("No answer from the radio on the %s port. Check the address, and that Network Control is ON in the radio's SET > Network menu.", what)
	}
	s.sendControl(6, 1)
	if !r.pump(3*time.Second, func() bool { return s.gotReady }) {
		return fmt.Errorf("The radio answered on the %s port but did not complete the handshake.", what)
	}
	s.up = true
	return nil
}

func (r *Radio) setAuth(b []byte, requestType byte) {
	be.PutUint32(b[0x10:], uint32(len(b)-0x10))
	b[0x14] = 1
	b[0x15] = requestType
	be.PutUint16(b[0x16:], r.authSeq)
	r.authSeq++
	le.PutUint16(b[0x1A:], r.tokReq)
	copy(b[0x1C:0x20], r.token[:])
}

func (r *Radio) sendToken(requestType byte) {
	b := r.ctl.newPacket(0x40)
	r.setAuth(b, requestType)
	be.PutUint16(b[0x24:], 0x0798)
	r.ctl.sendTracked(b)
}

func (r *Radio) sendOpenClose(open bool) {
	b := r.civ.newPacket(0x16)
	b[0x10], b[0x11] = 0xC0, 0x01
	be.PutUint16(b[0x13:], r.civSeq)
	r.civSeq++
	if open {
		b[0x15] = 0x04
	}
	r.civ.sendTracked(b)
}

func cText(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

// Connect logs into the radio and opens its CI-V stream.
func Connect(cfg Config) (*Radio, error) {
	port := cfg.ControlPort
	if port == 0 {
		port = 50001
	}
	addr, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(strings.TrimSpace(cfg.Host), strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("The radio address %q is not valid.", cfg.Host)
	}
	r := &Radio{
		host:    addr.IP,
		rx:      make(chan packet, 512),
		done:    make(chan struct{}),
		start:   time.Now(),
		authSeq: 0x30,
		tokReq:  uint16(rand.Intn(0xFFFE) + 1),
		CivAddr: 0x98,
	}
	if err := r.connect(cfg, addr); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

func (r *Radio) connect(cfg Config, addr *net.UDPAddr) error {
	var err error
	if r.ctl, err = r.newStream("control"); err != nil {
		return err
	}
	r.ctl.raddr = addr
	if err = r.openStream(r.ctl, "control"); err != nil {
		return err
	}

	// Log in.
	b := r.ctl.newPacket(0x80)
	r.setAuth(b, 0)
	copy(b[0x40:0x50], encodeLogin(cfg.User))
	copy(b[0x50:0x60], encodeLogin(cfg.Password))
	copy(b[0x60:0x70], clientName)
	r.ctl.sendTracked(b)
	if !r.pump(5*time.Second, func() bool { return r.loginResp != nil }) {
		return errors.New("The radio did not answer the login request.")
	}
	if bytes.Equal(r.loginResp[0x30:0x34], []byte{0xFF, 0xFF, 0xFF, 0xFE}) {
		return errors.New("The radio rejected the user name or password.")
	}
	copy(r.token[:], r.loginResp[0x1C:0x20])
	r.sendToken(2)

	if !r.pump(5*time.Second, func() bool { return r.caps != nil }) {
		return errors.New("Logged in, but the radio did not send its description.")
	}
	caps := r.caps
	r.Name = cText(caps[0x52:0x72])
	r.CivAddr = caps[0x94]
	if a := strings.TrimSpace(cfg.CivAddress); a != "" && a != "auto" {
		if v, err := strconv.ParseUint(a, 16, 8); err == nil {
			r.CivAddr = byte(v)
		}
	}

	// The radio reports whether another program already holds it.
	r.pump(1500*time.Millisecond, func() bool { return r.connInfo != nil })
	if ci := r.connInfo; ci != nil && le.Uint32(ci[0x60:]) != 0 {
		if who := cText(ci[0x64:0x74]); who != clientName {
			r.BusyWith = fmt.Sprintf("%s (%d.%d.%d.%d)", who, ci[0x84], ci[0x85], ci[0x86], ci[0x87])
		}
		if who := cText(ci[0x64:0x74]); who != clientName && !allowBusy {
			return fmt.Errorf("The radio's network connection is in use by '%s' (%d.%d.%d.%d). Close that program and try again.",
				who, ci[0x84], ci[0x85], ci[0x86], ci[0x87])
		}
	}

	// Ask for the CI-V stream. The sockets must exist first so the radio knows our ports.
	if r.civ, err = r.newStream("civ"); err != nil {
		return err
	}
	audio, err := r.newStream("audio") // reserved port only; no audio is exchanged
	if err != nil {
		return err
	}
	r.status = nil
	b = r.ctl.newPacket(0x90)
	r.setAuth(b, 3)
	if (caps[0x49] == 0x10 && caps[0x4A] == 0x80) || (caps[0x49] == 0x80 && caps[0x4A] == 0x10) {
		copy(b[0x27:0x30], caps[0x49:0x52]) // radios identified by MAC address
	} else {
		copy(b[0x20:0x30], caps[0x42:0x52]) // radios identified by GUID
	}
	copy(b[0x40:0x60], caps[0x52:0x72])
	copy(b[0x60:0x70], encodeLogin(cfg.User))
	b[0x70], b[0x71], b[0x72], b[0x73] = 1, 1, 4, 4
	be.PutUint32(b[0x74:], 16000)
	be.PutUint32(b[0x78:], 16000)
	be.PutUint32(b[0x7C:], uint32(r.civ.localPort))
	be.PutUint32(b[0x80:], uint32(audio.localPort))
	be.PutUint32(b[0x84:], 150)
	b[0x88] = 1
	r.ctl.sendTracked(b)
	if !r.pump(5*time.Second, func() bool { return r.status != nil }) {
		return errors.New("The radio did not answer the request to open the control stream.")
	}
	if bytes.Equal(r.status[0x30:0x34], []byte{0xFF, 0xFF, 0xFF, 0xFF}) {
		return errors.New("The radio refused the control stream. It may still be held by another session; wait a minute and try again.")
	}
	civPort := int(be.Uint16(r.status[0x42:]))
	if civPort == 0 {
		if r.BusyWith != "" {
			return fmt.Errorf("The radio would not open a second control stream while %s is connected.", r.BusyWith)
		}
		return errors.New("The radio did not give a CI-V port.")
	}
	r.civ.raddr = &net.UDPAddr{IP: r.host, Port: civPort}
	if err = r.openStream(r.civ, "CI-V"); err != nil {
		return err
	}
	r.sendOpenClose(true)
	r.pump(300*time.Millisecond, nil)
	return nil
}

// Close logs out and releases the radio's network connection.
func (r *Radio) Close() {
	if r.civ != nil && r.civ.up {
		r.sendOpenClose(false)
		r.pump(100*time.Millisecond, nil)
		r.civ.sendControl(5, 0)
		r.civ.up = false
	}
	if r.ctl != nil && r.ctl.up {
		if r.loginResp != nil {
			r.sendToken(1)
			r.pump(150*time.Millisecond, nil)
		}
		r.ctl.sendControl(5, 0)
		r.ctl.up = false
	}
	close(r.done)
	for _, s := range r.streams {
		s.conn.Close()
	}
}

var errNoAnswer = errors.New("no answer")
var errRejected = errors.New("radio rejected the command")

// civ sends one CI-V command and waits for the answer. For a read, prefixLen is
// the command length and the bytes after it are returned. For a write, pass a
// prefixLen longer than the body so only the radio's OK / NG answers match.
func (r *Radio) civCmd(body []byte, prefixLen int) ([]byte, error) {
	frame := append([]byte{0xFE, 0xFE, r.CivAddr, 0xE0}, body...)
	frame = append(frame, 0xFD)
	for try := 0; try < 2; try++ {
		r.frames = nil
		b := r.civ.newPacket(0x15 + len(frame))
		b[0x10] = 0xC1
		le.PutUint16(b[0x11:], uint16(len(frame)))
		be.PutUint16(b[0x13:], r.civSeq)
		r.civSeq++
		copy(b[0x15:], frame)
		r.civ.sendTracked(b)

		var data []byte
		var rerr error
		got := r.pump(1200*time.Millisecond, func() bool {
			for len(r.frames) > 0 {
				f := r.frames[0]
				r.frames = r.frames[1:]
				if f.dst != 0xE0 || f.src != r.CivAddr {
					continue
				}
				if len(f.body) == 1 && f.body[0] == 0xFB {
					data = []byte{}
					return true
				}
				if len(f.body) == 1 && f.body[0] == 0xFA {
					rerr = errRejected
					return true
				}
				if len(f.body) >= prefixLen && prefixLen <= len(body) && bytes.Equal(f.body[:prefixLen], body[:prefixLen]) {
					data = f.body[prefixLen:]
					return true
				}
			}
			return false
		})
		if got {
			return data, rerr
		}
	}
	return nil, errNoAnswer
}
