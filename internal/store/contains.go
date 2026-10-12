package store

import (
	"database/sql/driver"
	"strings"

	"modernc.org/sqlite"
)

// containsFunction(haystack, needle) is 1 when the lowercase needle occurs in
// haystack, case-folded, as stored or with Slack's three escapes decoded.
const containsFunction = "slack_contains"

var slackEscapes = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")

func init() {
	if err := sqlite.RegisterDeterministicScalarFunction(containsFunction, 2, slackContains); err != nil {
		panic(err)
	}
}

func slackContains(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	haystack, _ := args[0].(string)
	needle, _ := args[1].(string)
	lower := strings.ToLower(haystack)
	if strings.Contains(lower, needle) {
		return int64(1), nil
	}
	if strings.Contains(lower, "&") && strings.Contains(slackEscapes.Replace(lower), needle) {
		return int64(1), nil
	}
	return int64(0), nil
}

// containsClause appends the literal text filter on the messages row
// aliased by prefix ("m." or ""): its text, or an attachment's title, text,
// or field label or value.
func containsClause(q string, args []any, prefix, text string) (string, []any) {
	if text == "" {
		return q, args
	}
	needle := strings.ToLower(text)
	q += " AND (" + containsFunction + "(" + prefix + "text, ?) OR EXISTS (SELECT 1 FROM json_tree(" + prefix +
		"attachments) j WHERE j.key IN ('title', 'text', 'label', 'value') AND j.type = 'text' AND " +
		containsFunction + "(j.value, ?)))"
	return q, append(args, needle, needle)
}
