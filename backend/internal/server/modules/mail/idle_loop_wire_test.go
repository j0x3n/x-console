package mail

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

func TestFetchSummariesSinceSkipsAlreadySyncedUIDsBeforeFallback(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })

	var commands []string
	done := make(chan error, 1)
	go func() {
		_ = server.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.WriteString(server, "* PREAUTH [CAPABILITY IMAP4rev1] ready\r\n"); err != nil {
			done <- err
			return
		}
		reader := bufio.NewReader(server)
		line, err := reader.ReadString('\n')
		if err != nil {
			done <- err
			return
		}
		commands = append(commands, strings.TrimSpace(line))
		tag, _, _ := strings.Cut(line, " ")
		// Simulate a server returning an already-synced UID (<= 5) with an empty
		// header in response to UID FETCH 6:* (or a range query).
		if _, err := fmt.Fprintf(server, "* 1 FETCH (UID 5 BODY[HEADER.FIELDS (\"Subject\" \"From\" \"Date\" \"Message-ID\")] {2}\r\n\r\n)\r\n%s OK done\r\n", tag); err != nil {
			done <- err
			return
		}
		done <- nil
	}()

	c := imapclient.New(client, nil)
	if err := c.WaitGreeting(); err != nil {
		t.Fatal(err)
	}
	var set imap.UIDSet
	set.AddRange(5, 0)
	msgs, err := fetchSummariesSince(c, set, 6)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("expected 0 messages, got %d", len(msgs))
	}
	if len(commands) != 1 {
		t.Fatalf("expected 1 FETCH without full-header fallback, got %d: %q", len(commands), commands)
	}
}
