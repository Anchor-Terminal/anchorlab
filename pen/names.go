package pen

import (
	"net"
	"strings"
	"sync"
)

// names is the pen's name server. It answers that there's no such name to everything, at once, so a
// server that wants the network finds out straight away, and it keeps what was asked for.
type names struct {
	conn  net.PacketConn
	mu    sync.Mutex
	asked []string
	count int
}

func answerNames(c net.PacketConn) *names {
	n := &names{conn: c}
	go func() {
		buf := make([]byte, 4096)
		for {
			k, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			name, end := question(buf[:k])
			if end == 0 {
				continue
			}
			n.note(name)
			// the question back, as an answer that says the name doesn't exist
			out := append([]byte(nil), buf[:end]...)
			out[2], out[3] = 0x81, 0x83
			for i := 6; i < 12; i++ {
				out[i] = 0
			}
			c.WriteTo(out, from)
		}
	}()
	return n
}

// question reads the name a query asks for, and where the question ends; 0 for what isn't a query.
func question(b []byte) (string, int) {
	if len(b) < 17 || b[2]&0x80 != 0 || b[4] != 0 || b[5] != 1 {
		return "", 0
	}
	var parts []string
	at := 12
	for {
		if at >= len(b) {
			return "", 0
		}
		n := int(b[at])
		at++
		if n == 0 {
			break
		}
		if n > 63 || at+n > len(b) || len(parts) > 127 {
			return "", 0
		}
		parts = append(parts, string(b[at:at+n]))
		at += n
	}
	if at+4 > len(b) {
		return "", 0
	}
	return strings.ToLower(strings.Join(parts, ".")), at + 4
}

func (n *names) note(name string) {
	// a name with no dot is this machine or a search list's leavings, and the reverse zone is a lookup of
	// an address
	if !strings.Contains(name, ".") || strings.HasSuffix(name, ".arpa") || strings.HasSuffix(name, ".localdomain") || strings.HasSuffix(name, ".local") {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.count++
	if len(n.asked) < maxNames && !has(n.asked, name) {
		n.asked = append(n.asked, name)
	}
}

func (n *names) seen() ([]string, int) {
	if n == nil {
		return nil, 0
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.asked...), n.count
}

func (n *names) reset() {
	if n != nil {
		n.mu.Lock()
		n.asked, n.count = nil, 0
		n.mu.Unlock()
	}
}
