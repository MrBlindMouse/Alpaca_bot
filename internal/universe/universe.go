// Package universe reads the ordered ticker file.
package universe

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode"
)

// Load reads path. A .json file uses the object form from DESIGN; anything
// else is one symbol per line. Order is preserved. Duplicates keep the first.
func Load(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(path, b)
}

func Parse(name string, data []byte) ([]string, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if strings.HasSuffix(strings.ToLower(name), ".json") {
		return parseJSON(data)
	}
	return parseText(data), nil
}

func parseText(data []byte) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		sym := normalize(line)
		if sym == "" || seen[sym] {
			continue
		}
		seen[sym] = true
		out = append(out, sym)
	}
	return out
}

func parseJSON(data []byte) ([]string, error) {
	var doc struct {
		Symbols []json.RawMessage `json:"symbols"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("tickers json: %w", err)
	}
	if doc.Symbols == nil {
		return nil, fmt.Errorf("tickers json: missing symbols")
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range doc.Symbols {
		var sym string
		if err := json.Unmarshal(raw, &sym); err != nil {
			var obj struct {
				Symbol string `json:"symbol"`
			}
			if err2 := json.Unmarshal(raw, &obj); err2 != nil {
				return nil, fmt.Errorf("tickers json: %w", err)
			}
			sym = obj.Symbol
		}
		sym = normalize(sym)
		if sym == "" || seen[sym] {
			continue
		}
		seen[sym] = true
		out = append(out, sym)
	}
	return out, nil
}

func normalize(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	up := strings.ToUpper(s)
	for _, r := range up {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' {
			continue
		}
		return ""
	}
	return up
}
