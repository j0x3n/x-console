package mail_test

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/j0x3n/x-console/backend/internal/server/module"
	"github.com/j0x3n/x-console/backend/internal/server/modules/mail"
	"github.com/j0x3n/x-console/backend/internal/server/modules/mail/api"
	"github.com/j0x3n/x-console/backend/internal/server/testutil"
)

// wireFakeIMAP speaks minimal IMAP4rev1 + IDLE over TLS so tests can emit
// RFC 3501 `lastUID` responses to `(lastUID+1):*` and spurious IDLE updates.
type wireFakeIMAP struct {
	port int
	tls  *tls.Config

	mu             sync.Mutex
	uidFetchNext   atomic.Int32
	fullHdrFetches atomic.Int32
	idleEntries    atomic.Int32
	storeCalls     atomic.Int32

	returnLastUIDOnRange atomic.Bool
	spuriousIdleEvery    time.Duration
	lastIdleEntered      chan struct{}
}

func newWireFakeIMAP(t *testing.T) *wireFakeIMAP {
	t.Helper()
	h := httptest.NewTLSServer(http.NotFoundHandler())
	certs := h.TLS.Certificates
	pool := x509.NewCertPool()
	pool.AddCert(h.Certificate())
	h.Close()

	w := &wireFakeIMAP{lastIdleEntered: make(chan struct{}, 16)}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: certs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go w.serveConn(conn)
		}
	}()

	w.port = ln.Addr().(*net.TCPAddr).Port
	w.tls = &tls.Config{RootCAs: pool}
	return w
}

func (w *wireFakeIMAP) serveConn(conn net.Conn) {
	defer conn.Close()
	_, _ = io.WriteString(conn, "* OK [CAPABILITY IMAP4rev1 IDLE UIDPLUS] wire fake ready\r\n")
	r := bufio.NewReader(conn)
	header := "From: Alice <alice@example.com>\r\nSubject: Hello\r\nMessage-ID: <m1@example.com>\r\nDate: Wed, 01 Oct 2026 08:00:00 +0800\r\n\r\n"
	body := header + "Hello world"

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimSpace(line)
		tag, rest, ok := strings.Cut(trimmed, " ")
		if !ok {
			continue
		}
		upper := strings.ToUpper(rest)
		switch {
		case strings.HasPrefix(upper, "CAPABILITY"):
			_, _ = io.WriteString(conn, "* CAPABILITY IMAP4rev1 IDLE UIDPLUS\r\n")
			_, _ = fmt.Fprintf(conn, "%s OK CAPABILITY completed\r\n", tag)
		case strings.HasPrefix(upper, "LOGIN "):
			_, _ = fmt.Fprintf(conn, "%s OK [CAPABILITY IMAP4rev1 IDLE UIDPLUS] LOGIN completed\r\n", tag)
		case strings.HasPrefix(upper, "SELECT "):
			_, _ = io.WriteString(conn, "* 1 EXISTS\r\n* 0 RECENT\r\n* FLAGS (\\Seen \\Flagged)\r\n* OK [UIDVALIDITY 1] ok\r\n* OK [UIDNEXT 2] ok\r\n")
			_, _ = fmt.Fprintf(conn, "%s OK [READ-WRITE] SELECT completed\r\n", tag)
		case strings.HasPrefix(upper, "UID FETCH "):
			if strings.Contains(upper, "BODY.PEEK[HEADER]") {
				w.fullHdrFetches.Add(1)
			}
			if strings.Contains(upper, "2:*") {
				w.uidFetchNext.Add(1)
				if w.returnLastUIDOnRange.Load() {
					// Simulate Gmail/Aliyun RFC 3501 behavior: (lastUID+1):* returns UID 1.
					_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 1 FLAGS () INTERNALDATE \"01-Oct-2026 08:00:00 +0800\" BODYSTRUCTURE (\"TEXT\" \"PLAIN\" (\"CHARSET\" \"utf-8\") NIL NIL \"7BIT\" %d 1) BODY[HEADER.FIELDS (\"Subject\" \"From\" \"Date\" \"Message-ID\")] {%d}\r\n%s)\r\n", len(body), len(header), header)
				}
			} else if strings.Contains(upper, "FLAGS") {
				_, _ = io.WriteString(conn, "* 1 FETCH (UID 1 FLAGS ())\r\n")
			} else if strings.Contains(upper, "BODY.PEEK[") {
				if strings.Contains(upper, "<0.2048>") {
					_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 1 BODY[1]<0> {11}\r\nHello world)\r\n")
				} else if strings.Contains(upper, "HEADER.FIELDS") {
					_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 1 FLAGS () INTERNALDATE \"01-Oct-2026 08:00:00 +0800\" BODYSTRUCTURE (\"TEXT\" \"PLAIN\" (\"CHARSET\" \"utf-8\") NIL NIL \"7BIT\" %d 1) BODY[HEADER.FIELDS (\"Subject\" \"From\" \"Date\" \"Message-ID\")] {%d}\r\n%s)\r\n", len(body), len(header), header)
				} else {
					_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 1 BODY[]<0> {%d}\r\n%s)\r\n", len(body), body)
				}
			}
			_, _ = fmt.Fprintf(conn, "%s OK UID FETCH completed\r\n", tag)
		case strings.HasPrefix(upper, "FETCH "):
			_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 1 FLAGS () INTERNALDATE \"01-Oct-2026 08:00:00 +0800\" BODYSTRUCTURE (\"TEXT\" \"PLAIN\" (\"CHARSET\" \"utf-8\") NIL NIL \"7BIT\" %d 1) BODY[HEADER.FIELDS (\"Subject\" \"From\" \"Date\" \"Message-ID\")] {%d}\r\n%s)\r\n", len(body), len(header), header)
			_, _ = fmt.Fprintf(conn, "%s OK FETCH completed\r\n", tag)
		case strings.HasPrefix(upper, "UID STORE "):
			w.storeCalls.Add(1)
			_, _ = io.WriteString(conn, "* 1 FETCH (UID 1 FLAGS (\\Flagged))\r\n")
			_, _ = fmt.Fprintf(conn, "%s OK UID STORE completed\r\n", tag)
		case upper == "IDLE":
			w.idleEntries.Add(1)
			select {
			case w.lastIdleEntered <- struct{}{}:
			default:
			}
			_, _ = io.WriteString(conn, "+ idling\r\n")
			doneCh := make(chan string, 1)
			go func() {
				l, err := r.ReadString('\n')
				if err == nil {
					doneCh <- strings.TrimSpace(l)
				} else {
					close(doneCh)
				}
			}()
			var tick <-chan time.Time
			var ticker *time.Ticker
			w.mu.Lock()
			every := w.spuriousIdleEvery
			w.mu.Unlock()
			if every > 0 {
				ticker = time.NewTicker(every)
				tick = ticker.C
			}
		idleLoop:
			for {
				select {
				case line, ok := <-doneCh:
					if ticker != nil {
						ticker.Stop()
					}
					if !ok {
						return
					}
					if strings.EqualFold(line, "DONE") {
						_, _ = fmt.Fprintf(conn, "%s OK IDLE terminated\r\n", tag)
						break idleLoop
					}
				case <-tick:
					// Emit spurious unilateral flag update during IDLE.
					_, _ = io.WriteString(conn, "* 1 FETCH (FLAGS ())\r\n")
				}
			}
		case upper == "LOGOUT":
			_, _ = io.WriteString(conn, "* BYE logging out\r\n")
			_, _ = fmt.Fprintf(conn, "%s OK LOGOUT completed\r\n", tag)
			return
		default:
			_, _ = fmt.Fprintf(conn, "%s OK completed\r\n", tag)
		}
	}
}

func setupWireMail(t *testing.T) (*testutil.Env, *mail.Module, *wireFakeIMAP) {
	t.Helper()
	env := testutil.New(t)
	m, ok := module.Lookup[*mail.Module](env.App.Deps.Registry, mail.ServiceKey)
	if !ok {
		t.Fatal("mail module not registered")
	}
	wf := newWireFakeIMAP(t)
	mail.SetTLSConfig(m, wf.tls)
	mail.SetTimings(m, 100*time.Millisecond, time.Second)
	env.Elevate()
	return env, m, wf
}

func TestWorkerDoesNotSpinOnRangeReturningLastUID(t *testing.T) {
	env, m, wf := setupWireMail(t)
	mail.SetIdleSpinMinGap(m, 5*time.Second)
	wf.returnLastUIDOnRange.Store(true)

	var acc api.MailAccount
	env.MustDo(http.MethodPost, "/mail/accounts", map[string]any{
		"name": "Gmail", "email": user, "provider": "other",
		"imapHost": "127.0.0.1", "imapPort": wf.port, "password": pass,
	}, &acc)

	eventually(t, "initial sync + IDLE", func() bool {
		return wf.idleEntries.Load() >= 1 && len(list(t, env, "")) == 1
	})

	// Trigger a manual sync now that lastUID=1; server returns UID 1 for `2:*`.
	env.MustDo(http.MethodPost, fmt.Sprintf("/mail/accounts/%d/sync", acc.Id), nil, nil)
	eventually(t, "UID FETCH 2:* and re-enter IDLE", func() bool {
		return wf.uidFetchNext.Load() >= 1 && wf.idleEntries.Load() >= 2
	})

	// Sit in IDLE: must NOT self-wake and spin.
	time.Sleep(350 * time.Millisecond)
	if got := wf.uidFetchNext.Load(); got != 1 {
		t.Fatalf("expected 1 UID FETCH 2:*, got %d (self-waking loop)", got)
	}
	if got := wf.fullHdrFetches.Load(); got != 0 {
		t.Fatalf("expected 0 full-header fallback retries, got %d", got)
	}
	if got := wf.idleEntries.Load(); got != 2 {
		t.Fatalf("expected worker to stay in 2nd IDLE, got %d IDLE entries", got)
	}
}

func TestSpuriousIdleWakeupsThrottledWhileUserActionsImmediate(t *testing.T) {
	env, m, wf := setupWireMail(t)
	mail.SetIdleSpinMinGap(m, 400*time.Millisecond)
	wf.returnLastUIDOnRange.Store(true)

	wf.mu.Lock()
	wf.spuriousIdleEvery = 20 * time.Millisecond
	wf.mu.Unlock()

	var acc api.MailAccount
	env.MustDo(http.MethodPost, "/mail/accounts", map[string]any{
		"name": "Aliyun", "email": user, "provider": "other",
		"imapHost": "127.0.0.1", "imapPort": wf.port, "password": pass,
	}, &acc)

	eventually(t, "initial sync", func() bool {
		return len(list(t, env, "")) == 1 && wf.uidFetchNext.Load() >= 1
	})

	// Let spurious IDLE wakeups run for 550ms:
	// - First spurious wakeup syncs with 0 changes -> enters 400ms cooldown.
	// - During 400ms cooldown, spurious wakeups are held back.
	// - After 400ms, second empty sync -> enters 800ms cooldown.
	// So uidFetchNext should stay <= 3 (nowhere near 25+ spins at 20ms).
	time.Sleep(550 * time.Millisecond)
	beforeOp := wf.uidFetchNext.Load()
	if beforeOp > 3 {
		t.Fatalf("spurious IDLE wakeups were not throttled: uidFetchNext=%d in 550ms", beforeOp)
	}

	// Now queue a user action (flag message) while inside the 800ms cooldown.
	// It must wake IDLE and run immediately instead of waiting for cooldown.
	msgs := list(t, env, "")
	start := time.Now()
	env.MustDo(http.MethodPatch, fmt.Sprintf("/mail/messages/%d", msgs[0].Id), map[string]any{"flagged": true}, nil)
	elapsed := time.Since(start)
	if wf.storeCalls.Load() < 1 {
		t.Fatalf("expected user flag job to execute on worker connection, storeCalls=%d", wf.storeCalls.Load())
	}
	if elapsed > 300*time.Millisecond {
		t.Fatalf("user job was delayed by IDLE cooldown: took %v", elapsed)
	}
}
