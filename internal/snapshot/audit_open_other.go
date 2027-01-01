//go:build !unix

package snapshot

import "os"

func openAuditFile(root *os.Root, path string) (*os.File, error) { return root.Open(path) }
