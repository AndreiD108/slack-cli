# slack-cli

A Slack client for agents. One local daemon keeps a searchable archive; commands
return structured data for agents. Humans install the service, sign in, and
control consent for writes.

## Install

Release machinery is prepared, but this repository has not published a release.
Once release assets are available, this command downloads the installer and
installs the latest version. It needs neither Go nor a source checkout:

```sh
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' https://github.com/AndreiD108/slack-cli/releases/latest/download/install.sh -o install.sh && bash install.sh
```

Run as your normal user, not with sudo. Requirements:

- Bash, curl, tar, and `sha256sum` or `shasum`.
- Linux: systemd with a working user session. WSL also needs systemd enabled.
- macOS: launchd. Its native installation has not been verified.
- Slack sign-in: an installed Chromium-family browser and a graphical session,
  or a cookie from an existing signed-in browser (offered by the same command).

The installer verifies the archive's SHA-256 before replacing the binary. The
checksum and archive come from the same release; this detects corruption, not a
compromised publisher. Review `install.sh` before running it if needed.

The binary lives in `~/.local/lib/slack-cli`, with a link in `~/.local/bin`.
Add `~/.local/bin` to PATH if the installer asks. Data and login settings stay in
the platform's user directories; existing XDG settings are preserved.

To select a published version and opt into the Claude Code companion skill:

```sh
bash install.sh --version v1.2.3 --install-skill claude
```

Replace `v1.2.3` with a published tag. Omit `--version` to use the latest release.
The skill links from `~/.claude/skills/slack-cli` to a stable installed copy, not
a checkout. Existing unrelated skills are refused, never overwritten. Once
installed, the owned skill updates with each binary upgrade. Claude loads the
skill only when you run `/slack-cli`.

## Sign in

In a human terminal:

```sh
slack-cli auth login example-team.slack.com
slack-cli sync status --pretty
```

Use your own workspace address. The command asks whether to open a temporary
browser or paste a cookie from your existing browser. Use the arrow keys and
Enter to choose. Choose cookie entry for
headless systems or when sign-in requires your managed browser and its extensions.
Cookie input is hidden; no extra command or flag is needed.

With the browser option, sign in yourself and quit the temporary browser once
Slack opens. With either option, confirm the displayed identity in the terminal
and set a consent code. Agents use that code only for writes you approve.
Do not give an agent your Slack cookies or ask it to sign in for you.

Login success and service health do not mean the
archive is caught up. Reads return immediately with coverage information.

Keyword search works without external services. Semantic search is optional:
it needs a local embedder and a separate Postgres database with pgvector 0.8 or
newer. Set `SLACK_CLI_VECTOR_DSN` and, if needed, `SLACK_CLI_EMBED_SOCKET` in the
installed `daemon.env`, then restart the service using the installer's command.

Agents should use the companion skill as the map and each command's `--help`
for its exact signature.

## Upgrade or remove

Rerun the downloaded installer to upgrade, or use the retained installed copy:

```sh
bash ~/.local/lib/slack-cli/assets/scripts/install/install.sh
bash ~/.local/lib/slack-cli/assets/scripts/install/install.sh --uninstall
```

Uninstall keeps the archive, login registry, settings, and installer assets.
To delete them too, run the same command with `--uninstall --purge`. A later
purge still works offline after the binary has been removed. Only the owned
skill link is removed; a user replacement is left alone.

For development from a checkout with Go 1.26 or newer:

```sh
bash scripts/install/install.sh --source
```

## Validation status

| Target | Artifact build | Native validation |
|---|---|---|
| Linux amd64 | Built | Packaged binary version/help, isolated daemon health/shutdown, unit/help sandbox and synthetic browser integration verified; installer uses service stubs |
| Linux arm64 | Cross-built | Not verified |
| macOS amd64 | Cross-built | Not verified; launchd tested with stubs only |
| macOS arm64 | Cross-built | Not verified; launchd tested with stubs only |
| WSL | Uses Linux artifact | Not verified |

Browser lifecycle tests used Chrome 152 on Linux/X11 under a virtual display.
Native channel and thread composer checks passed on Linux/Firefox 157: private text
and image attachments, visible image previews, rich formatting, native sending,
and matching message/file-share readback. Guided Google sign-in, the browser/cookie
menu, session renewal, and temporary-file cleanup passed on Chrome 152/Linux/Wayland.
Other managed SSO/MFA remains unverified. The complete live smoke suite passed,
including draft scheduling with the daemon stopped, inbox delivery, and vector search.

## Release preparation

`bash scripts/release/build.sh v1.2.3 <new-output-directory>` creates all four
archives, `VERSION`, standalone `install.sh`, and `SHA256SUMS`. The manual GitHub
Actions workflow stores the same files as workflow artifacts. Neither path
creates a tag or publishes a release.

Archives include service assets, the companion skill, and a conservative bundle
of vendored dependency and Go runtime notices. `THIRD_PARTY_NOTICES.md` and those
notices do not grant a project license. No project license has been selected.
