package store

import (
	"database/sql"
	"errors"
	"fmt"
)

// Monitoring is a conversation's monitoring setting: the login's override,
// or auto to let the rule decide.
type Monitoring string

// Monitoring settings.
const (
	MonitoringAuto Monitoring = "auto"
	MonitoringOn   Monitoring = "on"
	MonitoringOff  Monitoring = "off"
)

// Valid reports whether m is a setting.
func (m Monitoring) Valid() bool {
	return m == MonitoringAuto || m == MonitoringOn || m == MonitoringOff
}

// monitoredExpr is the effective monitoring flag of a conversations row.
const monitoredExpr = "(monitoring = 'on' OR (monitoring = 'auto' AND monitoring_auto = 1))"

// Monitored is the effective monitoring flag: the override when set, else
// the rule's latest result.
func (c Conversation) Monitored() bool {
	switch c.Monitoring {
	case MonitoringOn:
		return true
	case MonitoringOff:
		return false
	}
	return c.MonitoringAuto
}

// Tier is the conversation's search tier now.
func (c Conversation) Tier() Tier { return TierOf(c.Kind, c.Joined, c.Monitored()) }

// SetMonitoring stores the login's monitoring override and queues a tier
// change for the search index when the effective tier moved. It reports
// whether the setting changed.
func (t *TeamTx) SetMonitoring(conversation string, m Monitoring) (bool, error) {
	if !m.Valid() {
		return false, fmt.Errorf("set monitoring of %s: %q is not auto, on, or off", conversation, m)
	}
	c, err := t.Conversation(conversation)
	if err != nil {
		return false, fmt.Errorf("set monitoring of %s: %w", conversation, err)
	}
	if c.Monitoring == m {
		return false, nil
	}
	if _, err := t.exec("UPDATE conversations SET monitoring = ?, updated_at = ? WHERE team_id = ? AND id = ?",
		string(m), t.now.UnixMilli(), t.team, conversation); err != nil {
		return false, fmt.Errorf("set monitoring of %s: %w", conversation, err)
	}
	before := c.Tier()
	c.Monitoring = m
	if c.Tier() != before {
		if err := t.enqueue(t.team, conversation, "", "", OpTier); err != nil {
			return false, err
		}
	}
	return true, nil
}

// BotPosts counts a conversation's stored messages and, among them, the bot
// posts the monitoring rule counts.
func (t *Tx) BotPosts(team, conversation string) (messages, botPosts int, err error) {
	err = t.queryRow(`SELECT COUNT(*), COALESCE(SUM(bot_post), 0) FROM messages
		WHERE team_id = ? AND conversation_id = ? AND deleted = 0`, team, conversation).Scan(&messages, &botPosts)
	if err != nil {
		return 0, 0, fmt.Errorf("count bot posts of %s: %w", conversation, err)
	}
	return messages, botPosts, nil
}

// SetMonitoringAuto records the monitoring rule's result for a conversation
// and reports whether its effective tier moved. The caller (the search
// index) moves the chunks itself.
func (t *Tx) SetMonitoringAuto(team, conversation string, monitoring bool) (moved bool, err error) {
	// The flag moves the tier only while the setting is auto.
	var auto bool
	err = t.queryRow(`UPDATE conversations SET monitoring_auto = ?1 WHERE team_id = ?2 AND id = ?3 AND monitoring_auto <> ?1
		RETURNING monitoring = 'auto'`, boolInt(monitoring), team, conversation).Scan(&auto)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("set monitoring of %s: %w", conversation, err)
	}
	return auto, nil
}
