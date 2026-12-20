//go:build !darwin

package feishu

import (
	"fmt"
	"os"
)

func getSecret(id string) (string, error) {
	if os.Getenv("CODEBAY_FEISHU_APP_ID") == id {
		return os.Getenv("CODEBAY_FEISHU_APP_SECRET"), nil
	}
	return "", fmt.Errorf("set CODEBAY_FEISHU_APP_ID and CODEBAY_FEISHU_APP_SECRET")
}
func putSecret(id, secret string) error {
	if v, _ := getSecret(id); v == secret {
		return nil
	}
	return fmt.Errorf("use CODEBAY_FEISHU_APP_ID and CODEBAY_FEISHU_APP_SECRET")
}
