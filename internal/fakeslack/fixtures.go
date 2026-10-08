package fakeslack

import (
	"os"
	"path/filepath"
	"runtime"
)

// fixtureDir is test/fixtures/slack, found from this source file so tests in
// any package can load it.
var fixtureDir = func() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "test", "fixtures", "slack")
}()

// Fixture reads test/fixtures/slack/<name>. A missing fixture panics: it is
// a broken test, not a runtime condition.
func Fixture(name string) []byte {
	b, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		panic("fakeslack: " + err.Error())
	}
	return b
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
