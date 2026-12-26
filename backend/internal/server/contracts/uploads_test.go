package contracts

import (
	"fmt"
	"slices"
	"testing"
)

func TestReplaceUploadLinks(t *testing.T) {
	text := "![a](/api/v1/files/1) <img src=\"/api/v1/files/12?thumb=true\"> " +
		"![b](https://panel.example/api/v1/files/3 \"t\") /api/v1/files/1\n" +
		"![外](https://evil.example/api/v1/files/4) https://evil.example/api/v1/files/5"
	got := ReplaceUploadLinks(text, "https://panel.example/", func(id int64, alt string) (string, bool) {
		return fmt.Sprintf("<%d%s>", id, alt), true
	})
	want := "<1a> <img src=\"<12>\"> <3b> <1>\n" +
		"![外](https://evil.example/api/v1/files/4) https://evil.example/api/v1/files/5"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if ids := UploadLinks(text, "https://panel.example"); !slices.Equal(ids, []int64{1, 3, 12}) {
		t.Fatalf("ids: %v", ids)
	}
}
