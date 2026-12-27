package review

import (
	"strings"
	"testing"
)

const good = `{"summary":"s","category":"bugfix","confidence":9,"checks":{"hard_to_reverse":false,` +
	`"interface_change":false,"untested_behavior":true,"tests_weakened":false,"arbitrary_decision":false},"findings":[]}`

func wrap(s string) []byte { return []byte(`{"status":"SUCCESS","structured_output":` + s + `}`) }

func TestParse(t *testing.T) {
	v, err := Parse(wrap(good))
	if err != nil || v.Confidence != 9 || !v.Checks.UntestedBehavior {
		t.Fatalf("%+v, %v", v, err)
	}
	tests := map[string]struct {
		out  []byte
		want string
	}{
		"빈 출력":        {nil, "JSON"},
		"실패 상태":       {[]byte(`{"status":"ERROR","structured_output":` + good + `}`), "ERROR"},
		"판정 없음":       {[]byte(`{"status":"SUCCESS","response":"문제없습니다","denied_actions":[{}]}`), "structured_output"},
		"null 판정":     {wrap("null"), "항목이 없습니다"},
		"findings 빠짐": {wrap(strings.Replace(good, `,"findings":[]`, "", 1)), "findings"},
		"질문 빠짐":       {wrap(strings.Replace(good, `"tests_weakened":false,`, "", 1)), "tests_weakened"},
		"질문이 null":    {wrap(strings.Replace(good, `"tests_weakened":false`, `"tests_weakened":null`, 1)), "tests_weakened"},
		"범위 밖 확신도":    {wrap(strings.Replace(good, ":9", ":95", 1)), "95"},
		"모르는 항목":      {wrap(strings.Replace(good, `"summary"`, `"approve":true,"summary"`, 1)), "approve"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(tt.out); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, %q가 들어 있어야 함", err, tt.want)
			}
		})
	}
}
