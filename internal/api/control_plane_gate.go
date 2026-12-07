package api

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// controlPlaneGate coordinates short-lived API/background database work with
// live restore. Restore preparation happens outside the gate; only the final
// quiesce/swap/reopen window enters maintenance mode.
type controlPlaneGate struct {
	maintenanceMu sync.Mutex
	mu            sync.RWMutex
	maintenance   atomic.Bool
	networkMu     sync.Mutex
	networkNext   uint64
	network       map[uint64]context.CancelFunc
}

func (g *controlPlaneGate) beginMaintenance() {
	// Serialize restore windows so one restore cannot clear the maintenance
	// flag while a second restore already owns the exclusive gate.
	g.maintenanceMu.Lock()
	g.maintenance.Store(true)
	g.networkMu.Lock()
	for _, cancel := range g.network {
		cancel()
	}
	g.networkMu.Unlock()
	g.mu.Lock()
}

// External collectors participate in the same DB lifetime gate, but a restore
// cancels their remote I/O before waiting for the read lease to drain.
func (g *controlPlaneGate) withNetworkRead(parent context.Context, timeout time.Duration, fn func(context.Context)) bool {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	g.networkMu.Lock()
	if g.maintenance.Load() {
		g.networkMu.Unlock()
		return false
	}
	if g.network == nil {
		g.network = map[uint64]context.CancelFunc{}
	}
	g.networkNext++
	id := g.networkNext
	g.network[id] = cancel
	g.networkMu.Unlock()
	defer func() {
		g.networkMu.Lock()
		delete(g.network, id)
		g.networkMu.Unlock()
	}()
	return g.withRead(func() {
		if ctx.Err() == nil {
			fn(ctx)
		}
	})
}

func (g *controlPlaneGate) endMaintenance() {
	g.mu.Unlock()
	g.maintenance.Store(false)
	g.maintenanceMu.Unlock()
}

func (g *controlPlaneGate) withRead(fn func()) bool {
	if fn == nil || g.maintenance.Load() {
		return false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.maintenance.Load() {
		return false
	}
	fn()
	return true
}

// controlPlaneMux keeps the existing ServeMux registration API while making
// every /api request participate in the restore gate. The restore upload itself
// is exempt because it acquires the exclusive gate only after the backup has
// already been fully prepared and validated.
type controlPlaneMux struct {
	mux  *http.ServeMux
	gate *controlPlaneGate
}

func newControlPlaneMux(g *controlPlaneGate) *controlPlaneMux {
	return wrapControlPlaneMux(http.NewServeMux(), g)
}

func wrapControlPlaneMux(mux *http.ServeMux, g *controlPlaneGate) *controlPlaneMux {
	if mux == nil {
		mux = http.NewServeMux()
	}
	return &controlPlaneMux{mux: mux, gate: g}
}

func (m *controlPlaneMux) Handle(pattern string, handler http.Handler) {
	m.mux.Handle(pattern, handler)
}

func (m *controlPlaneMux) HandleFunc(pattern string, handler http.HandlerFunc) {
	m.mux.HandleFunc(pattern, handler)
}

func (m *controlPlaneMux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if m == nil || m.mux == nil {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	isAPI := strings.HasPrefix(r.URL.Path, "/api/")
	if isAPI {
		w.Header().Set("Cache-Control", "no-store")
	}
	isRestore := r.URL.Path == "/api/system/restore/upload"
	if !isAPI || isRestore || m.gate == nil {
		m.mux.ServeHTTP(w, r)
		return
	}
	if m.gate.maintenance.Load() {
		http.Error(w, "system_restore_in_progress", http.StatusServiceUnavailable)
		return
	}
	m.gate.mu.RLock()
	defer m.gate.mu.RUnlock()
	if m.gate.maintenance.Load() {
		http.Error(w, "system_restore_in_progress", http.StatusServiceUnavailable)
		return
	}
	m.mux.ServeHTTP(w, r)
}
