package channelmcp

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/htmlbundle"
)

func Hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func validFile(p string) bool {
	if !fs.ValidPath(p) || strings.ContainsAny(p, "\\:\x00") || p == "." {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

// File I/O runs on the member's machine. Paths always refer to its configured
// project root. Never overwrite a checkout file or follow a link out of it.
func withFiles(cwd string, req Call, send func(Call) Result) Result {
	req.Data = nil
	publish := req.Name == "artifact_publish"
	download := req.Name == "artifact_read" && req.Args.Action == "download"
	if !publish && !download {
		return send(req)
	}
	p := req.Args.Path
	if publish && req.Args.Kind == "" {
		low := strings.ToLower(p)
		if strings.HasSuffix(low, ".html") || strings.HasSuffix(low, ".htm") {
			req.Args.Kind = htmlbundle.Kind
		}
	}
	if !validFile(p) {
		return Result{Error: "expected a relative non-hidden project path"}
	}
	// Ask the window before reading any bytes on the remote host. The
	// publish operation checks again after transfer to handle policy changes.
	if publish {
		check := req
		check.Name = "check." + req.Name
		if r := send(check); r.Error != "" {
			return r
		}
	}
	if publish && req.Args.Kind == htmlbundle.Kind {
		raw, warnings, err := htmlbundle.Capture(cwd, p)
		if err != nil {
			return Result{Error: err.Error()}
		}
		req.Data = raw
		res := send(req)
		if res.Error == "" && len(warnings) > 0 {
			res.Text += "\nPreview warning: " + strings.Join(warnings, " ")
		}
		return res
	}
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return Result{Error: err.Error()}
	}
	defer root.Close()
	if publish {
		parts := strings.Split(p, "/")
		for i := 1; i < len(parts); i++ {
			info, err := root.Lstat(strings.Join(parts[:i], "/"))
			if err != nil || !info.IsDir() {
				return Result{Error: "invalid directory or symbolic link"}
			}
		}
		info, err := root.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() > MaxFile {
			return Result{Error: "expected regular project file up to 16 MiB"}
		}
		f, err := root.Open(p)
		if err != nil {
			return Result{Error: err.Error()}
		}
		defer f.Close()
		req.Data, err = io.ReadAll(io.LimitReader(f, MaxFile+1))
		if err != nil || len(req.Data) > MaxFile {
			return Result{Error: "file read failed or file too large"}
		}
		return send(req)
	}
	res := send(req)
	if res.Error != "" {
		return res
	}
	if Hash(res.Data) != res.Digest {
		return Result{Error: "file digest mismatch"}
	}
	if err = root.MkdirAll("codebay-inbox", 0700); err != nil {
		return Result{Error: err.Error()}
	}
	if strings.Contains(p, "/") {
		return Result{Error: "download requires a file name without directories"}
	}
	info, err := root.Lstat("codebay-inbox")
	if err != nil || !info.IsDir() {
		return Result{Error: "inbox must be a real directory"}
	}
	dest := "codebay-inbox/" + p
	f, err := root.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, fs.ErrExist) {
		info, e := root.Lstat(dest)
		if e == nil && info.Mode().IsRegular() && info.Size() == int64(len(res.Data)) {
			if old, e := root.ReadFile(dest); e == nil && Hash(old) == res.Digest {
				return Result{Text: dest + " sha256=" + res.Digest}
			}
		}
	}
	if err != nil {
		return Result{Error: err.Error()}
	}
	_, err = f.Write(res.Data)
	cerr := f.Close()
	if err != nil || cerr != nil {
		root.Remove(dest)
		return Result{Error: "failed to write file"}
	}
	return Result{Text: dest + " sha256=" + res.Digest}
}
