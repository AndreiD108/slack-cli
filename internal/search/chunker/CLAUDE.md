# chunker

Turns rendered Slack messages into search chunks: threads are containers, a message is cut only when it
alone is too big, short timeline messages grow by their neighbours. Pure functions, no storage; the
stateful side is `internal/search/index`. See `../CLAUDE.md` for the wider system.

## Scope

Everything under `internal/search/chunker/`, including the inline token counter and hash. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
blake3/                    BLAKE3-256 hash mode, portable (inline: libraries below the star bar)
  blake3.go                compression, chunk/parent tree, Sum256
  blake3_test.go           official test vectors (hash mode, lengths 0–102400)
splitter/                  the one place a message is cut
  splitter.go              Split: blank-line runs → newline runs → space runs → token cuts; Nearest boundary picker
  splitter_test.go         chain fall-through, delimiter on the left, rune-safe token cuts, tie and reservation rules
tokens/                    o200k_base token counting, inline (embedded vocabulary from openai/tiktoken)
  testdata/
    o200k.json             tiktoken 0.14 token end offsets for 349 texts
  o200k_base.tiktoken.gz   upstream vocabulary, gzipped; sha256 of the plain file pinned in tests
  scan.go                  hand-written o200k pre-tokenizer (no lookahead in Go regexp)
  tokens.go                lazy vocabulary load, byte-pair merge, Count / Ends (-1 / nil when unavailable)
  tokens_test.go           vocabulary hash, exact match with tiktoken fixtures, long pre-tokens
chunker.go                 Version, tunables, Message/Chunk, Measure, assembly, hash, overlap of split pieces
container.go               Thread (whole ≤450, message-boundary split, oversized message → splitter), Seed (growth/split)
container_test.go          whole/band/split threads, unsatisfiable partition kept, overlap cap, growth, seed identity, hash
render.go                  Render: "@name: text", Slack markup (mentions, channels, links, entities) to plain text, files
render_test.go             mentions, specials, links, entities, files
```
<!-- END FILE TREE -->

## Rules

- Bump `Version` on any change to emitted chunks (text, splits, tunables): daemons then rebuild every workspace.
- Token counts must match tiktoken `o200k_base`; regenerate `tokens/testdata/o200k.json` with Python tiktoken
  when touching `scan.go` or `tokens.go`.
