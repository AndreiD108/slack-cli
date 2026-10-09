package wire

// Vector addon states in Health.
const (
	VectorOff      = "off"      // not configured: search is keyword-only, with no footer
	VectorReady    = "ready"    // connected, validated, backlog empty, index caught up
	VectorDegraded = "degraded" // see reason
)

// Reasons the vector addon is degraded. All but embedder_changed and
// catching_up also appear as the reason of a semantic_unavailable footer.
const (
	SemanticConfig              = "config"               // settings incomplete or invalid
	SemanticDatabaseMissing     = "database_missing"     // the DSN's database does not exist
	SemanticDatabaseUnavailable = "database_unavailable" // Postgres unreachable or failing
	SemanticPGVectorMissing     = "pgvector_missing"     // pgvector absent or too old
	SemanticEmbedderUnavailable = "embedder_unavailable" // the embedder does not answer
	SemanticEmbedderDimension   = "embedder_dimension"   // vectors of the wrong size: stopped
	SemanticValidating          = "validating"           // the embedder is being checked
	SemanticEmbedderChanged     = "embedder_changed"     // rebuilding for a new embedder
	VectorCatchingUp            = "catching_up"          // backlog or index work queued
)

// VectorHealth is the vector addon's part of Health.
type VectorHealth struct {
	State      string `json:"state"`
	Reason     string `json:"reason,omitempty"`
	Message    string `json:"message,omitempty"`
	Backlog    int64  `json:"backlog"`              // embed backlog rows queued
	Generation int    `json:"generation,omitempty"` // embedding generation in use
}
