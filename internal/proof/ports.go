package proof

import (
	"fmt"
	"net"
	"sync"
)

// PortPool allocates isolated ephemeral ports in [start, end] for parallel dev servers.
type PortPool struct {
	mu    sync.Mutex
	start int
	end   int
	inUse map[int]bool
}

// NewPortPool constructs a PortPool covering [start, end].
func NewPortPool(start, end int) *PortPool {
	if start <= 0 {
		start = 4400
	}
	if end < start {
		end = start + 99
	}
	return &PortPool{
		start: start,
		end:   end,
		inUse: make(map[int]bool),
	}
}

// Acquire reserves an available TCP port that is not currently bound on localhost.
func (p *PortPool) Acquire() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for port := p.start; port <= p.end; port++ {
		if p.inUse[port] {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		_ = ln.Close()
		p.inUse[port] = true
		return port, nil
	}
	return 0, fmt.Errorf("no free ephemeral ports in range %d-%d", p.start, p.end)
}

// Release returns a port back to the pool.
func (p *PortPool) Release(port int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.inUse, port)
}
