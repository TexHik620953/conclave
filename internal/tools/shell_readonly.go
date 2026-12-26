package tools

import (
	"regexp"
	"strings"
)

var (
	shellTempRedirect = regexp.MustCompile(`>>?\s*("[^"]*"|'[^']*'|[^\s;&|]+)`)
	shellTempVarPath  = regexp.MustCompile(`^\$\{?[A-Za-z_][A-Za-z0-9_]*\}?(?:/|$)`)
)

func isTempShellPath(raw string) bool {
	p := strings.Trim(strings.TrimSpace(raw), `"'`)
	if p == "" {
		return false
	}
	if p == "/dev/null" {
		return true
	}
	lower := strings.ToLower(p)
	for _, prefix := range []string{"/tmp/", "/var/tmp/", "/private/tmp/", "%temp%\\", "%tmp%\\", "$env:temp", "$env:tmp"} {
		if strings.HasPrefix(lower, strings.ToLower(prefix)) {
			return true
		}
	}
	if strings.HasPrefix(p, "$") && shellTempVarPath.MatchString(p) {
		name := strings.ToUpper(p)
		return strings.Contains(name, "TMP") || strings.Contains(name, "TEMP")
	}
	return false
}

func stripSafeTempRedirects(command string) (string, bool) {
	matches := shellTempRedirect.FindAllStringSubmatch(command, -1)
	for _, m := range matches {
		if len(m) < 2 || !isTempShellPath(m[1]) {
			return "", false
		}
	}
	command = shellTempRedirect.ReplaceAllString(command, " ")
	if strings.ContainsAny(command, "><`") || strings.Contains(command, "$(") {
		return "", false
	}
	return command, true
}

func argsOutsideRepo(fields []string) bool {
	seenPath := false
	for _, f := range fields {
		if strings.HasPrefix(f, "-") || strings.Contains(f, "=") && !strings.ContainsAny(f, `/\`) {
			continue
		}
		seenPath = true
		if !isTempShellPath(f) {
			return false
		}
	}
	return seenPath
}
