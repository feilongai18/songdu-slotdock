package main

// Synthetic capacity harness: two logical nodes, no outbound requests and
// no dependency on production accounts. Run with SD_SOAK=30m and -timeout 40m.
import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type timingKey struct{}

func TestSoak(t *testing.T) {
	duration, err := time.ParseDuration(os.Getenv("SD_SOAK"))
	if err != nil || duration < 10*time.Second {
		t.Skip("opt-in load test")
	}
	s := testCenter(t, true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var samples []time.Duration
	var lock sync.Mutex
	clients := make([]string, 10)
	var targets []string
	for n := 0; n < 10; n++ {
		a := newItem("instances", fmt.Sprintf("soak%02d", n), "ready")
		a.Node = fmt.Sprintf("lab-node-%d", n%2)
		a.IP = "203.0.113.80"
		a.Mode = "api"
		a.Template = "cliproxy"
		a.Runtime = a.ID
		a.Models = []string{"soak"}
		a.Protocols = protocols
		a.Checked = now()
		a.Limit = 2
		a.Verified = true
		a.Proxy = random(10)
		if err = s.save(a, Secrets{}); err != nil {
			t.Fatal(err)
		}
		_, clients[n] = testKey(t, s, a.ID, "soak")
		targets = append(targets, a.ID)
	}
	s.tests = func(c context.Context, node string, j Job, f streamFunc) (Result, error) {
		if j.Op == "check" {
			return Result{IP: j.Instance.IP}, nil
		}
		elapsed := time.Since(c.Value(timingKey{}).(time.Time))
		lock.Lock()
		samples = append(samples, elapsed)
		lock.Unlock()
		res := Result{Code: 200, Content: "application/json"}
		if strings.Contains(string(j.Body), "stream") {
			res.Content = "text/event-stream"
			end := time.NewTimer(min(10*time.Minute, duration-time.Second))
			defer end.Stop()
			tick := time.NewTicker(2 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-c.Done():
					return res, c.Err()
				case <-end.C:
					return res, f(res, []byte("data: [DONE]\n\n"))
				case <-tick.C:
					if e := f(res, []byte("data: {\"choices\":[{}]}\n\n")); e != nil {
						return res, e
					}
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
		return res, f(res, []byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}
	go s.monitor(ctx)
	start := time.Now()
	var wg sync.WaitGroup
	for worker := 0; worker < 20; worker++ {
		wg.Add(1)
		go func(k int) {
			defer wg.Done()
			for tick := 0; time.Since(start) < duration; tick++ {
				if k == 1 && tick%30 == 0 {
					t.Logf("elapsed %s", time.Since(start))
				}
				text := `{"model":"soak"}`
				if k == 0 {
					text = `{"model":"soak","stream":true}`
				}
				r := httptest.NewRequestWithContext(context.WithValue(ctx, timingKey{}, time.Now()), "POST", "http://localhost"+protocols[0], strings.NewReader(text))
				r.Header.Set("Authorization", "Bearer "+clients[k/2])
				w := httptest.NewRecorder()
				s.routes().ServeHTTP(w, r)
				if w.Code != 200 || k == 0 && !strings.Contains(w.Body.String(), "[DONE]") {
					t.Errorf("worker %d: %d", k, w.Code)
					return
				}
				if k == 0 {
					t.Logf("SSE closed normally after %s", time.Since(start))
					return
				}
				time.Sleep(3900 * time.Millisecond)
			}
		}(worker)
	}
	wg.Wait()
	cancel()
	for _, id := range targets {
		if s.active[id] != 0 {
			t.Fatal("concurrency not released")
		}
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	if len(samples) == 0 {
		t.Fatal("no traffic")
	}
	t.Logf("duration=%s samples=%d dispatch p95=%s stream=%s", time.Since(start), len(samples), samples[(len(samples)*95-1)/100], min(10*time.Minute, duration-time.Second))
}
