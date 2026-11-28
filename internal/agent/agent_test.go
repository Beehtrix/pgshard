package agent

import "testing"

func TestIdentify(t *testing.T) {
	tests := []struct {
		name   string
		params map[string]string
		want   string
	}{
		{"no options", map[string]string{"user": "faranjit"}, Anonymous},
		{"empty options", map[string]string{"options": ""}, Anonymous},
		{"separate -c", map[string]string{"options": "-c pgshard.agent_id=billing-bot"}, "billing-bot"},
		{"joined -c", map[string]string{"options": "-cpgshard.agent_id=billing-bot"}, "billing-bot"},
		{"escaped space in value", map[string]string{"options": `-c pgshard.agent_id=a\ b`}, Anonymous},
		{"other setting only", map[string]string{"options": "-c statement_timeout=5s"}, Anonymous},
		{"agent id among others", map[string]string{
			"options": "-c statement_timeout=5s -c pgshard.agent_id=reader -c work_mem=64MB",
		}, "reader"},
		{"dangling -c", map[string]string{"options": "-c"}, Anonymous},
		{"no value", map[string]string{"options": "-c pgshard.agent_id"}, Anonymous},
		{"empty value", map[string]string{"options": "-c pgshard.agent_id="}, Anonymous},
		{"newline splits value", map[string]string{"options": "-c pgshard.agent_id=evil\nagent=admin"}, "evil"},
		{"punctuation rejected", map[string]string{"options": "-c pgshard.agent_id=drop;table"}, Anonymous},
		{"dotted and colonned accepted", map[string]string{"options": "-c pgshard.agent_id=team.svc:v1"}, "team.svc:v1"},
	}

	for _, tt := range tests {
		if got := Identify(tt.params); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestIdentifyRejectsOverlongID(t *testing.T) {
	long := ""
	for range maxIDLen + 1 {
		long += "a"
	}
	if got := Identify(map[string]string{"options": "-c " + OptionKey + "=" + long}); got != Anonymous {
		t.Errorf("got %q, want %q", got, Anonymous)
	}
}

func TestParseOptionsKeepsOtherSettings(t *testing.T) {
	opts := ParseOptions("-c statement_timeout=5s -c pgshard.agent_id=reader")
	if opts["statement_timeout"] != "5s" {
		t.Errorf("statement_timeout: got %q", opts["statement_timeout"])
	}
	if opts[OptionKey] != "reader" {
		t.Errorf("%s: got %q", OptionKey, opts[OptionKey])
	}
}
