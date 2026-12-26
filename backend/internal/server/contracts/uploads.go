package contracts

import (
	"regexp"
	"strconv"
	"strings"
)

// B270: the images in Markdown text, for models and coding tools.

// FileOwner is a record that uploaded files belong to, such as ("issue", 3).
type FileOwner struct {
	Kind string
	ID   int64
}

// MarkdownImageQuery asks for the uploaded images that text links to. Only
// uploads of one of Owners are read.
type MarkdownImageQuery struct {
	Markdown string
	// Draft is text being sent now, such as a note. It may also link to
	// uploads that no record has claimed yet.
	Draft  string
	Owners []FileOwner
}

// MarkdownImage is one uploaded image.
type MarkdownImage struct {
	ID   int64
	MIME string
	Data []byte
}

const (
	// MaxMarkdownImages and MaxMarkdownImageBytes limit what one run gets.
	MaxMarkdownImages     = 10
	MaxMarkdownImageBytes = 10 << 20
)

var (
	// ![alt](/api/v1/files/1 "title"), then any other mention of the address.
	uploadEmbed = regexp.MustCompile(`!?\[([^\]\n]*)\]\(\s*<?([^\s()<>]*?)/api/v1/files/([0-9]+)(?:\?[^\s()<>]*)?>?(?:\s+"[^"\n]*")?\s*\)`)
	uploadBare  = regexp.MustCompile(`([A-Za-z0-9._~:/%@-]*?)/api/v1/files/([0-9]+)\b(?:\?[A-Za-z0-9._~=&%-]*)?`)
)

// ReplaceUploadLinks rewrites every link to an upload of this site with what
// fn returns; ok false keeps the link. A link is an upload when it is a path
// on its own or starts with publicURL: other sites are left alone.
func ReplaceUploadLinks(markdown, publicURL string, fn func(id int64, alt string) (string, bool)) string {
	publicURL = strings.TrimRight(publicURL, "/")
	replace := func(re *regexp.Regexp, text string, prefix, number, alt int) string {
		return re.ReplaceAllStringFunc(text, func(link string) string {
			parts := re.FindStringSubmatch(link)
			if parts[prefix] != "" && parts[prefix] != publicURL {
				return link
			}
			id, err := strconv.ParseInt(parts[number], 10, 64)
			if err != nil {
				return link
			}
			description := ""
			if alt > 0 {
				description = parts[alt]
			}
			if out, ok := fn(id, description); ok {
				return out
			}
			return link
		})
	}
	return replace(uploadBare, replace(uploadEmbed, markdown, 2, 3, 1), 1, 2, 0)
}

// UploadLinks returns the ids of the uploads that text links to, each once,
// in the order they appear.
func UploadLinks(markdown, publicURL string) []int64 {
	var ids []int64
	seen := map[int64]bool{}
	ReplaceUploadLinks(markdown, publicURL, func(id int64, _ string) (string, bool) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
		// Replaced by nothing, so the second pass does not report it again.
		return "", true
	})
	return ids
}
