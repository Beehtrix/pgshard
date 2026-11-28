package agent

import (
	"strings"
	"unicode"
)

// OptionKey is the startup option carrying the asserted agent identity:
//
//	psql "postgresql://user@localhost:6161/db?options=-c pgshard.agent_id=billing-bot"
//
// The name is dotted so Postgres accepts it as a custom GUC, which lets the
// startup message be replayed to a shard verbatim. The shard can then read it
// back with current_setting('pgshard.agent_id').
const OptionKey = "pgshard.agent_id"

const Anonymous = "-"

// maxIDLen bounds the identity so a client cannot bloat every log line.
const maxIDLen = 64

func Identify(params map[string]string) string {
	id := ParseOptions(params["options"])[OptionKey]
	if !validID(id) {
		return Anonymous
	}
	return id
}

func ParseOptions(s string) map[string]string {
	out := make(map[string]string)
	fields := splitEscaped(s)

	for i := 0; i < len(fields); i++ {
		var setting string

		switch {
		case fields[i] == "-c":
			if i+1 >= len(fields) {
				return out
			}
			i++
			setting = fields[i]
		case strings.HasPrefix(fields[i], "-c"):
			setting = strings.TrimPrefix(fields[i], "-c")
		default:
			continue
		}

		if name, value, ok := strings.Cut(setting, "="); ok {
			out[name] = value
		}
	}

	return out
}

func splitEscaped(s string) []string {
	var (
		fields  []string
		current strings.Builder
		escaped bool
	)

	flush := func() {
		if current.Len() > 0 {
			fields = append(fields, current.String())
			current.Reset()
		}
	}

	for _, r := range s {
		switch {
		case escaped:
			current.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case unicode.IsSpace(r):
			flush()
		default:
			current.WriteRune(r)
		}
	}

	flush()

	return fields
}

// validID keeps identities to a conservative charset. The identity reaches log
// files and, later, audit records, so a newline or control character in it is a
// forgery tool rather than a cosmetic problem.
func validID(id string) bool {
	if id == "" || len(id) > maxIDLen {
		return false
	}

	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.', r == ':':
		default:
			return false
		}
	}

	return true
}
