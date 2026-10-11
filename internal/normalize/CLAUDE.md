# normalize

Slack message content for storage and native editable rich text for drafts. See `../../CLAUDE.md` for the wider system.

## Scope

Everything under `internal/normalize/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
attachments.go         attachment summaries: card/link/quote/app, text fallback, fields and footer
attachments_test.go    attachment-kind fixtures, image-only omission, fallback and malformed-field cases
blocks.go              blocks → mrkdwn: headers, sections, context, rich text and reference tokens
blocks_test.go         supported blocks and rich-text runs, ignored layout, reference preservation
draft_blocks.go        mrkdwn → editable native rich text: styles, references, emoji, lists, quotes and code
draft_blocks_test.go   native styles/references, lists/quotes/code, literal markers and empty input
measure_test.go        (measure) read-only archive sample: reference preservation and per-row decode timing
message.go             stored message content, bot-name precedence, attachment-column JSON
message_test.go        message content, username fallback, junk JSON and attachment-column round trip
references.go          deduplicated mentions/links; block-only references folded into stored text
references_test.go     reference folding/order/deduplication, empty-text fallback and preserved labels
```
<!-- END FILE TREE -->
