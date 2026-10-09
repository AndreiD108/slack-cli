package index

// The monitoring rule: a conversation whose stored messages are nearly all
// bot posts (a bot's message with no quote, link, or app attachment) is
// monitoring output. Evaluated over every stored message, never a window;
// a conversation below the minimum is never classified by the rule.
const (
	monitoringMinMessages = 100
	monitoringShare       = 0.95
)

// monitoring applies the rule to a conversation's counts.
func monitoring(messages, botPosts int) bool {
	return messages >= monitoringMinMessages && float64(botPosts) >= monitoringShare*float64(messages)
}

// classify re-evaluates the rule for the pass's conversation and records
// the result; moved is true when that changed the conversation's tier.
func (w *writer) classify() (moved bool, err error) {
	messages, botPosts, err := w.tx.BotPosts(w.team, w.conv)
	if err != nil {
		return false, err
	}
	return w.tx.SetMonitoringAuto(w.team, w.conv, monitoring(messages, botPosts))
}
