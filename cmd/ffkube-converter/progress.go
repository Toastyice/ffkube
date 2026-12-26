package main

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Toastyice/ffkube/internal/convert"
)

type progressStatus struct {
	log    *slog.Logger
	logged time.Time
	now    atomic.Pointer[convert.Progress]
	share  convert.ShareWatch
}

// set stores every value but logs at most every 10 seconds.
func (p *progressStatus) set(now convert.Progress) {
	p.now.Store(&now)
	if (now.Stage == convert.StageEncoding || now.Stage == convert.StageCopying) && time.Since(p.logged) >= 10*time.Second {
		p.logged = time.Now()
		p.log.Info(strings.ToLower(now.Stage), "percent", now.Percent, "fps", now.FPS,
			"remaining", time.Duration(now.RemainingSeconds)*time.Second)
	}
}

func (p *progressStatus) serve(addr string) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /progress", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var now convert.Progress
		if p := p.now.Load(); p != nil { // else not started yet
			now = *p
		}
		now.ShareSilent = p.share.Silent()
		_ = json.NewEncoder(w).Encode(now)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(l) }() // until the program ends
	return nil
}
