package fakeslack

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// fixtureDir is this package's testdata, found from this source file so
// tests in any package can load it.
var fixtureDir = func() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "testdata")
}()

// Fixture reads testdata/<name>. A missing fixture panics: it is
// a broken test, not a runtime condition.
func Fixture(name string) []byte {
	b, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		panic("fakeslack: " + err.Error())
	}
	return b
}

// EventFixtures reads testdata/events: one websocket event per file, keyed
// by file name without .json: the type, then ".subtype" when set, then
// "~variant" when a kind has more than one shape.
func EventFixtures() map[string][]byte {
	paths, err := filepath.Glob(filepath.Join(fixtureDir, "events", "*.json"))
	if err != nil {
		panic("fakeslack: " + err.Error())
	}
	out := make(map[string][]byte, len(paths))
	for _, p := range paths {
		name := strings.TrimSuffix(filepath.Base(p), ".json")
		out[name] = Fixture(filepath.Join("events", name+".json"))
	}
	return out
}

// ServeFixtures answers the bootstrap, list, and history methods from the
// fixture set. History and users.list are two pages each.
func (s *Server) ServeFixtures() {
	for _, m := range []string{"auth.test", "client.userBoot", "client.counts", "conversations.list", "conversations.replies", "users.info"} {
		s.Reply(m, Fixture(m+".json"))
	}
	s.ReplyPages("conversations.history", map[string][]byte{
		"":            Fixture("conversations.history.page1.json"),
		"bmV4dDoxMDA": Fixture("conversations.history.page2.json"),
	})
	s.ReplyPages("users.list", map[string][]byte{
		"":             Fixture("users.list.page1.json"),
		"dXNlcjpVMDAy": Fixture("users.list.page2.json"),
	})
}
