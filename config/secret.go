package config

import (
	"io"
	"os"
	"strings"
)

// ReadTGT reads a browser-issued ticket from an inherited anonymous pipe.
// XTB_TGT remains a manual fallback, but the browser launcher never uses it.
func ReadTGT() (string, error) {
	if os.Getenv("XTB_TGT_FD") == "3" {
		file := os.NewFile(3, "xtb-tgt")
		if file == nil {
			return "", os.ErrInvalid
		}
		defer file.Close()
		value, err := io.ReadAll(io.LimitReader(file, 4096))
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(value)), nil
	}
	return strings.TrimSpace(os.Getenv("XTB_TGT")), nil
}
