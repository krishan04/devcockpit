package security

import (
	"regexp"
	"strings"
)

var (
	reAWSKey   = regexp.MustCompile(`AKIA[0-9A-Z]{16}`)
	reAPIKey   = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`)
	reGHToken  = regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`)
	reSlackTok = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}`)
	reJWT      = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)
	reBearer   = regexp.MustCompile(`(?i)(authorization:\s*bearer\s+|bearer\s+)[A-Za-z0-9._~+/-]+=*`)
	reEnvAssign = regexp.MustCompile(`(?im)^(\s*(?:export\s+)?[A-Z0-9_]*(?:SECRET|TOKEN|PASSWORD|PASSWD|API_KEY|PRIVATE_KEY|ACCESS_KEY)[A-Z0-9_]*\s*=\s*)(.+)$`)
)

// RedactSecrets masks common credentials and .env values before output leaves the machine.
// Fast substring pre-checks avoid regex scans on high-throughput terminal logs.
func RedactSecrets(input string) string {
	out := input
	if strings.Contains(out, "AKIA") {
		out = reAWSKey.ReplaceAllString(out, `[REDACTED_AWS_KEY]`)
	}
	if strings.Contains(out, "sk-") {
		out = reAPIKey.ReplaceAllString(out, `[REDACTED_API_KEY]`)
	}
	if strings.Contains(out, "ghp_") || strings.Contains(out, "gho_") ||
		strings.Contains(out, "ghu_") || strings.Contains(out, "ghs_") || strings.Contains(out, "ghr_") {
		out = reGHToken.ReplaceAllString(out, `[REDACTED_GH_TOKEN]`)
	}
	if strings.Contains(out, "xox") {
		out = reSlackTok.ReplaceAllString(out, `[REDACTED_SLACK_TOKEN]`)
	}
	if strings.Contains(out, "eyJ") {
		out = reJWT.ReplaceAllString(out, `[REDACTED_JWT]`)
	}
	if strings.Contains(out, "earer") || strings.Contains(out, "EARER") {
		out = reBearer.ReplaceAllString(out, `${1}[REDACTED_TOKEN]`)
	}
	if strings.Contains(out, "=") {
		upper := strings.ToUpper(out)
		if strings.Contains(upper, "SECRET") ||
			strings.Contains(upper, "TOKEN") ||
			strings.Contains(upper, "PASS") ||
			strings.Contains(upper, "KEY") {
			out = reEnvAssign.ReplaceAllString(out, `${1}[REDACTED]`)
		}
	}
	return out
}

// RedactBytes masks common credentials in raw terminal output bytes.
func RedactBytes(b []byte) []byte {
	return []byte(RedactSecrets(string(b)))
}
