package gitread

import (
	"context"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// Remote is one named place git fetches from.
type Remote struct {
	Name string
	// URL is the fetch URL. A remote configured with a separate push URL still
	// fetches from this one, and pushing is a different question.
	URL string
}

// Tag is one ref under refs/tags.
type Tag struct {
	Name string
	// Hash is the object the tag names: the tag object for an annotated tag,
	// which git peels when asked to walk history, and the commit for a
	// lightweight one.
	Hash string
	// Message is the first line of the tag's own message, or of the commit for a
	// lightweight tag, which has no message of its own.
	Message string
	// Annotated reports a tag object rather than a bare ref.
	Annotated bool
}

// TagFormat is the for-each-ref format: four %1f-separated fields.
//
// %1f rather than NUL because a tag message is a commit or tag subject — free
// text — and the separator has to be one no field can contain. The ref-filter
// format language has %1f; the hex escapes of %(if) are a different language.
const TagFormat = "%(refname:short)%1f%(objectname)%1f%(subject)%1f%(objecttype)"

// Remotes is git's remote table, one entry per name.
func (r Reader) Remotes(
	ctx context.Context, repositoryRoot string,
) ([]Remote, error) {
	output, err := r.Runner.Query(ctx, repositoryRoot, gitx.TierRead, "remote", "-v")
	if err != nil {
		return nil, err
	}
	if output.Status != 0 {
		return nil, gitError("remote -v", output)
	}
	return ParseRemotes(output.Stdout), nil
}

// ParseRemotes reads git remote -v.
//
// A remote prints one line per URL per direction — "origin<TAB><url> (fetch)" —
// and a remote with its own push URL prints twice, so the first line for a name
// wins: git prints the fetch URL first, and that is the one being reported.
func ParseRemotes(text string) []Remote {
	var remotes []Remote
	seen := make(map[string]bool)

	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		name, rest, found := strings.Cut(line, "\t")
		if !found || name == "" {
			continue
		}
		url := rest
		if trimmed, ok := strings.CutSuffix(url, " (fetch)"); ok {
			url = trimmed
		} else if trimmed, ok := strings.CutSuffix(url, " (push)"); ok {
			url = trimmed
		}
		if url == "" || seen[name] {
			continue
		}
		seen[name] = true
		remotes = append(remotes, Remote{Name: name, URL: url})
	}
	return remotes
}

// Tags is git's tag table, in ref order as for-each-ref prints it.
func (r Reader) Tags(ctx context.Context, repositoryRoot string) ([]Tag, error) {
	output, err := r.Runner.Query(ctx, repositoryRoot, gitx.TierRead,
		"for-each-ref", "--format="+TagFormat, "refs/tags")
	if err != nil {
		return nil, err
	}
	if output.Status != 0 {
		return nil, gitError("for-each-ref", output)
	}
	return ParseTags(output.Stdout), nil
}

// ParseTags parses for-each-ref --format=TagFormat over refs/tags. A record with
// fewer fields than the format asks for is a shape this build does not model and
// is dropped rather than read wrongly.
func ParseTags(text string) []Tag {
	var tags []Tag
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\x1f")
		if len(fields) < 4 {
			continue
		}
		name := strings.TrimSpace(fields[0])
		if name == "" {
			continue
		}
		tags = append(tags, Tag{
			Name:      name,
			Hash:      strings.TrimSpace(fields[1]),
			Message:   strings.TrimSpace(fields[2]),
			Annotated: strings.TrimSpace(fields[3]) == "tag",
		})
	}
	return tags
}
