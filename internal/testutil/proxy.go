package testutil

import (
	"net"
	"strconv"
	"sync"
	"testing"
)

type proxyMode int

const (
	proxyForward proxyMode = iota
	proxyCut
	proxyHang
)

// Proxy is a TCP proxy to a test database, for tests in which the database
// goes away. The container is shared by every test in the package, so it can't
// be stopped.
type Proxy struct {
	target string
	ln     net.Listener

	mu    sync.Mutex
	mode  proxyMode
	conns map[net.Conn]bool
}

// StartProxy starts a proxy to db, and returns it with db's address replaced
// by the proxy's. It stops when the test ends.
func StartProxy(t testing.TB, db Database) (*Proxy, Database) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &Proxy{
		target: net.JoinHostPort(db.Host, strconv.Itoa(int(db.Port))),
		ln:     ln,
		conns:  map[net.Conn]bool{},
	}
	go p.accept()
	t.Cleanup(func() {
		ln.Close()
		p.Cut()
	})
	db.Host = "127.0.0.1"
	db.Port = uint16(ln.Addr().(*net.TCPAddr).Port)
	return p, db
}

// Cut closes every connection, and each new one as it's made, as when the
// database stops.
func (p *Proxy) Cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mode = proxyCut
	for c := range p.conns {
		c.Close()
	}
	clear(p.conns)
}

// Hang stops answering, on open connections and new ones, without closing any,
// as when packets to the database are lost.
func (p *Proxy) Hang() { p.set(proxyHang) }

// Restore forwards new connections again. One that hung stays hung, as its
// bytes are gone.
func (p *Proxy) Restore() { p.set(proxyForward) }

func (p *Proxy) set(m proxyMode) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mode = m
}

// admit records c, or closes it if the proxy is cut. It returns the mode.
func (p *Proxy) admit(c net.Conn) proxyMode {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mode == proxyCut {
		c.Close()
	} else {
		p.conns[c] = true
	}
	return p.mode
}

func (p *Proxy) forwarding() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mode == proxyForward
}

func (p *Proxy) accept() {
	for {
		client, err := p.ln.Accept()
		if err != nil {
			return
		}
		if p.admit(client) != proxyForward {
			continue
		}
		server, err := net.Dial("tcp", p.target)
		if err != nil {
			client.Close()
			continue
		}
		if p.admit(server) == proxyCut {
			client.Close()
			continue
		}
		go p.pump(client, server)
		go p.pump(server, client)
	}
}

// pump copies from src to dst until either closes, or the proxy hangs: then it
// stops for good and leaves both open.
func (p *Proxy) pump(dst, src net.Conn) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if !p.forwarding() {
			return
		}
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				err = werr
			}
		}
		if err != nil {
			src.Close()
			dst.Close()
			return
		}
	}
}
