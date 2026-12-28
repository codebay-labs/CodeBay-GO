package bilicontext

import (
	_ "embed"
	"encoding/base64"
	"fmt"
	"path/filepath"
)

//go:embed google_fold.mjs
var googleFoldLoader []byte

const googleKernel = "bili-GMQIBOHH.js"

// Only the supervised proxy gets this process-local ESM loader. Never rewrite
// installed packages, CLIs, or user-level Node settings.
func googleFoldArgs(rt RuntimeInfo) []string {
	if rt.PkgRoot == "" || readBiliVersion(rt.PkgRoot) != "0.1.219" {
		return nil
	}
	kernel, err := filepath.EvalSymlinks(filepath.Join(rt.PkgRoot, "dist", "chunks", googleKernel))
	if err != nil {
		return nil
	}
	moduleURL := func(data []byte) string {
		return "data:text/javascript;base64," + base64.StdEncoding.EncodeToString(data)
	}
	bootstrap := fmt.Sprintf(`import {register} from "node:module";
 import {isMainThread} from "node:worker_threads";
 if(isMainThread) register(%q,{data:%q});`, moduleURL(googleFoldLoader), fileURLFromPath(kernel))
	return []string{"--import", moduleURL([]byte(bootstrap))}
}
