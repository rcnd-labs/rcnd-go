// Package depcheck 는 패키지 사이의 의존 규칙을 검사하는 테스트 전용 패키지이다.
package depcheck

import (
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const modulePath = "github.com/rcnd-labs/rcnd-go"

// allowed 는 패키지별로 import 할 수 있는 common 내부 패키지이다. (CONTRIBUTING.md 의 "패키지 의존 규칙"과 같아야 한다)
var allowed = map[string][]string{
	"ctxs":           {},
	"utils":          {},
	"clocks":         {},
	"dss":            {"utils"},
	"logs":           {"ctxs", "utils"},
	"dbs":            {"ctxs", "logs", "dss"},
	"apps":           {"ctxs", "logs", "utils"},
	"logs/logtest":   {"logs"},
	"examples/hello": {"apps", "ctxs", "logs"},
}

// forbiddenExternal 은 비테스트 코드에서 import 하면 안 되는 외부 패키지 접두어이다.
var forbiddenExternal = map[string][]string{
	"dbs": {"modernc.org/sqlite", "github.com/mattn/go-sqlite3", "github.com/go-sql-driver", "github.com/jackc/pgx", "github.com/lib/pq"},
}

func TestImportRules(t *testing.T) {
	// 비테스트 코드의 import 만 본다. (TestImports 는 제외)
	out, err := exec.Command("go", "list", "-f", "{{.ImportPath}} {{join .Imports \" \"}}", modulePath+"/...").Output()
	if err != nil {
		// import 순환 등으로 go list 가 실패하면 원인은 stderr 에 있다.
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			t.Fatalf("go list 실행 실패(import 순환 등): %v\n%s", err, exitErr.Stderr)
		}
		t.Fatalf("go list 실행 실패: %v", err)
	}

	seen := map[string]bool{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		pkg := strings.TrimPrefix(fields[0], modulePath+"/")
		if strings.HasPrefix(pkg, "internal/") {
			continue
		}
		seen[pkg] = true

		allow, ok := allowed[pkg]
		if !ok {
			t.Errorf("%s: 허용 표에 없는 패키지이다. internal/depcheck 의 allowed 에 추가하고 CONTRIBUTING.md 의 패키지 의존 규칙을 고친다", pkg)
			continue
		}
		for _, imp := range fields[1:] {
			if rest, isCommon := strings.CutPrefix(imp, modulePath+"/"); isCommon {
				if !slices.Contains(allow, rest) {
					t.Errorf("%s 가 %s 를 import 한다 (허용: %v)", pkg, rest, allow)
				}
				continue
			}
			for _, prefix := range forbiddenExternal[pkg] {
				if strings.HasPrefix(imp, prefix) {
					t.Errorf("%s 의 비테스트 코드가 외부 드라이버 %s 를 import 한다", pkg, imp)
				}
			}
		}
	}

	// 허용 표의 패키지가 실제로 존재하는지 확인한다. (이름 변경으로 검사가 비는 것을 막음)
	for pkg := range allowed {
		if !seen[pkg] {
			t.Errorf("허용 표의 %s 패키지가 없다", pkg)
		}
	}
}
