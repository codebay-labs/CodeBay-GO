package htmlbundle

import (
	"bytes"
	"errors"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var (
	cssURL    = regexp.MustCompile(`(?is)url\(\s*["']?([^"'()]+)["']?\s*\)`)
	cssImport = regexp.MustCompile(`(?is)@import\s*["']([^"']+)["']`)
	jsImport  = regexp.MustCompile(`(?m)(?:\b(?:import|export)\s+[^\r\n;]*?\bfrom\s*|\bimport\s*\(\s*|\bimport\s+|\bfetch\s*\(\s*|\bnew\s+URL\s*\(\s*)["']([^"'\r\n]+)["']`)
	jsDynamic = regexp.MustCompile(`(?i)\b(?:fetch\s*\(|import\s*\(|new\s+(?:URL|WebSocket|Worker|EventSource|XMLHttpRequest)\s*\(|sendBeacon\s*\()`)
)

// resolveReference returns a safe local dependency, or a blocked resource
// indication. URL queries/fragments do not change the captured asset.
func resolveReference(from, ref string) (name string, blocked bool, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "#") {
		return "", false, nil
	}
	low := strings.ToLower(ref)
	if strings.HasPrefix(low, "data:image/") || strings.HasPrefix(low, "data:font/") {
		return "", false, nil
	}
	if strings.HasPrefix(ref, "/") || strings.ContainsAny(ref, "\\\x00") || strings.Contains(ref, "${") {
		return "", true, nil
	}
	u, e := url.Parse(ref)
	if e != nil {
		return "", true, nil
	}
	if u.Scheme != "" || u.Host != "" || u.Opaque != "" || u.User != nil || strings.HasPrefix(u.Path, "/") || strings.ContainsAny(u.Path, "\\\x00") {
		return "", true, nil
	}
	if u.Path == "" {
		return "", false, nil
	}
	name = path.Clean(path.Join(path.Dir(from), u.Path))
	if name == "." || name == ".." || strings.HasPrefix(name, "../") {
		return "", false, errors.New("demo reference escapes its directory")
	}
	if !validAsset(name) {
		return "", false, errors.New("demo references sensitive or unsupported local asset")
	}
	return name, false, nil
}

func references(name string, data []byte) ([]string, bool) {
	var refs []string
	warning := false
	add := func(s string) {
		if len(refs) < MaxFiles*4 {
			refs = append(refs, s)
		} else {
			warning = true
		}
	}
	css := func(s string) {
		for _, m := range cssURL.FindAllStringSubmatch(s, MaxFiles*4) {
			add(m[1])
		}
		for _, m := range cssImport.FindAllStringSubmatch(s, MaxFiles*4) {
			add(m[1])
		}
		if strings.Contains(s, "url(var(") {
			warning = true
		}
	}
	js := func(s string) {
		for _, m := range jsImport.FindAllStringSubmatch(s, MaxFiles*4) {
			add(m[1])
		}
		if jsDynamic.MatchString(s) {
			warning = true
		}
	}
	switch AssetMIME(name) {
	case "text/css; charset=utf-8":
		css(string(data))
	case "text/javascript; charset=utf-8":
		js(string(data))
	case "text/html; charset=utf-8", "image/svg+xml":
		// The tokenizer avoids retaining an arbitrary multi-megabyte DOM or
		// recursively walking attacker-controlled node depth.
		z := html.NewTokenizer(bytes.NewReader(data))
		z.SetMaxBuf(MaxAsset)
		inside := ""
		for count := 0; count < 200000; count++ {
			tokenType := z.Next()
			switch tokenType {
			case html.ErrorToken:
				if z.Err() != io.EOF {
					warning = true
				}
				return refs, warning
			case html.TextToken:
				switch inside {
				case "style":
					css(string(z.Text()))
				case "script":
					js(string(z.Text()))
				}
			case html.EndTagToken:
				tag, _ := z.TagName()
				if string(tag) == inside {
					inside = ""
				}
			case html.StartTagToken, html.SelfClosingTagToken:
				tok := z.Token()
				tag := strings.ToLower(tok.Data)
				attrs := map[string]string{}
				for _, a := range tok.Attr {
					attrs[strings.ToLower(a.Key)] = a.Val
				}
				if v := attrs["style"]; v != "" {
					css(v)
				}
				switch tag {
				case "base", "iframe", "frame", "object", "embed", "form":
					warning = true
				case "meta":
					if strings.EqualFold(attrs["http-equiv"], "refresh") {
						warning = true
					}
				case "script":
					add(attrs["src"])
					inside = "script"
				case "style":
					inside = "style"
				case "link":
					for _, rel := range strings.Fields(strings.ToLower(attrs["rel"])) {
						switch rel {
						case "stylesheet", "icon", "preload", "modulepreload", "manifest", "apple-touch-icon":
							add(attrs["href"])
						}
					}
				case "img", "source", "video", "audio", "track", "input":
					add(attrs["src"])
					add(attrs["poster"])
					if v := attrs["srcset"]; v != "" {
						if strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "data:") {
							warning = true
						} else {
							for _, item := range strings.Split(v, ",") {
								if f := strings.Fields(item); len(f) > 0 {
									add(f[0])
								}
							}
						}
					}
				case "image", "use", "a":
					add(attrs["href"])
				}
			}
		}
		warning = true // dependency scan bound reached

	}
	return refs, warning
}
