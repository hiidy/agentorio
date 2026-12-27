package task

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	got, err := Parse("# T1: 로그인 수정\r\nverify: go test ./... -run 'A:B'\r\ntimeout: 20m\r\nreview: human\r\n\r\n- 401을 반환한다\r\n\r\n- 범위 밖: 가입\r\n")
	if err != nil {
		t.Fatal(err)
	}
	want := Task{
		ID: "T1", Title: "로그인 수정", Verify: "go test ./... -run 'A:B'",
		Timeout: 20 * time.Minute, Human: true, Body: "- 401을 반환한다\n\n- 범위 밖: 가입",
	}
	if got != want {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestParseErrors(t *testing.T) {
	tests := map[string]struct{ src, want string }{
		"빈 파일":       {"", "첫 줄"},
		"ID 없음":      {"# 제목만\nverify: true\n\n본문", "첫 줄"},
		"verify 없음":  {"# T1: 제목\n\n본문", "verify 줄이 없습니다"},
		"verify가 빔":  {"# T1: 제목\nverify:\n\n본문", "verify 줄이 없습니다"},
		"떨어진 verify": {"# T1: 제목\n\nverify: true\n\n본문", "verify 줄이 없습니다"},
		"모르는 항목":     {"# T1: 제목\nverfy: true\n\n본문", "모르는 항목"},
		"잘못된 시간":     {"# T1: 제목\nverify: true\ntimeout: 20\n\n본문", "timeout"},
		"잘못된 리뷰":     {"# T1: 제목\nverify: true\nreview: none\n\n본문", "review: human"},
		"본문 없음":      {"# T1: 제목\nverify: true\n", "본문"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(tt.src)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, %q가 들어 있어야 함", err, tt.want)
			}
		})
	}
}

func TestLoad(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, Dir), 0o755); err != nil {
		t.Fatal(err)
	}
	src := []byte("# T1: 제목\nverify: true\n\n본문\n")
	for _, name := range []string{"T1.md", "T2.md"} {
		if err := os.WriteFile(filepath.Join(root, Dir, name), src, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Load(root, "T1"); err != nil {
		t.Errorf("T1: %v", err)
	}
	for id, want := range map[string]string{
		"T2": "파일 이름과 다릅니다", "T9": "파일이 없습니다", "../T1": "쓸 수 없습니다", "-f": "쓸 수 없습니다",
	} {
		if _, err := Load(root, id); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, %q가 들어 있어야 함", id, err, want)
		}
	}
}
