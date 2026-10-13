# slack-cli

Give your agent your Slack. What can happen? Right?

slack-cli lets your coding agent read, search, and write in Slack as you. A small
local service keeps your workspace archived on your machine, so the agent finds
things instantly and never waits on Slack. Anything it sends needs a consent code
that only you set.

![Your agent sorts out a colleague's problem in Slack, then reports back](docs/media/hero.gif)

## Things you can ask your agent

- **"Mira in #payments has a problem, check and sort it out with her. Lmk when done. Consent code: 1234"**
  It reads the channel, works it out with her in Slack, and tells you how it ended.
- **"What did we decide about the cache migration a few weeks back?"**
  It searches the archive, reads the thread, and answers with who decided what, and when.
- **"Find everything I told people I'd do this month. What's still open?"**
  It goes through your own messages and checks each thread for a follow-up.
- **"Catch me up on #platform and my DMs since this morning."**
  A short summary instead of an hour of scrolling.
- **"Keep an eye on #incidents while I'm in this meeting. If anyone mentions billing, summarize it for me."**
  It follows the channel live.
- **"Draft replies to my unanswered DMs. I'll review them in Slack."**
  The drafts wait in Slack's composer; nothing is sent until you send it.

![Your agent recalls an old decision from the archive](docs/media/recall.gif)

## What your agent gets

| | Commands |
|---|---|
| Find | `search`, `conversations`, `members` |
| Read | `messages`, `threads`, `files download` |
| Write | `messages send/reply/edit/delete`, `reactions`, `drafts`, `saved`, `reminders`, `read`, `sections` |
| Live | `watch` |

Writes need your consent code, except drafts, which stay unsent until you send
them. Every command answers in JSON, and every failure names the command that
fixes it. The companion skill for Claude Code gives the agent the map; each command's
`--help` has the details.

## How it works

The service keeps a live connection to Slack and fills the archive in the
background, newest messages first, then further back. Reads come from the
archive, so they are instant. When a conversation isn't fully archived yet, the
reply says so.

![sync status while the archive fills](docs/media/sync.gif)

## Install

```sh
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' https://github.com/AndreiD108/slack-cli/releases/latest/download/install.sh -o install.sh && bash install.sh --install-skill claude
```

Run it as your normal user. On WSL, enable systemd first. Omit
`--install-skill claude` if you don't use Claude Code; with it, the skill loads
when you type `/slack-cli`.

## Sign in

In your terminal:

```sh
slack-cli auth login your-team.slack.com
slack-cli sync status --pretty
```

slack-cli uses your browser's Slack session, the same way the Slack web app does.
The login command opens a temporary browser for you to sign in, or takes a
cookie from a browser where you are already signed in. Then you confirm the
account and set the consent code. Your agent asks you for this code before it
posts or changes anything in Slack. Reading and drafting don't need it.

## Update

```sh
slack-cli update
```

Updates run only when you ask.

## Remove

```sh
bash ~/.local/lib/slack-cli/assets/scripts/install/install.sh --uninstall
```

This keeps your archive, logins, and settings; add `--purge` to delete them too.

## License

MIT. Dependency notices are in `THIRD_PARTY_NOTICES.md`.
