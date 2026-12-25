# Security review, 2026-12-11

Two AI reviewers with no prior context attacked the code with proof-of-concept
tests. **This is not an independent human audit.** All findings below were
fixed, with regression tests, except where stated.

## Fixed

| Severity | Finding | Fix |
| -------- | ------- | --- |
| High | A program holding the daemon's port while it was stopped received the token | The CLI and SDK use a socket in the private data folder; TCP refuses the token |
| High | The dashboard sign-in code appeared in the process list | The address is passed to the browser on stdin |
| High | Invisible characters could hide part of an approval | Every summary and workflow prompt shows them as escapes; `web_fetch` takes visible ASCII only |
| Medium | Scripts named by a command or MCP server could be writable | Folders of every file or folder argument, and link targets, are protected |
| Medium | Replacing an MCP server, or removing `-read-only`, did not affect grants | Grants pin the program and secrets; the read-only mark is checked on each call |
| Medium | Cancelling a workflow could leave a step queued | Run and execution are cancelled in one transaction |
| Low | `git_show` accepted file IDs, showing hidden files | Only commits are accepted |
| Low | A web-only agent fetched without approval | Every fetch is approved |
| Low | `recall` returned unreviewed text from earlier runs | Now a separate tool, `recall_runs` |
| Low | Replaced agent and workflow versions could be started | Refused |
| Low | Input typed ahead, or a double click, could approve an unseen question | Input is flushed; dashboard buttons arm after a delay |
| Low | An MCP schema could make validation take exponential time | References are limited |
| Low | MCP working folder, tool names, and descriptions | Fixed folder, restricted names, full descriptions |

Also found and fixed while reviewing: `edit_file` errors revealed the contents
of write-only folders (it now needs read access), git could fetch from a
partial clone's remote, and MCP errors could echo secrets.

## Added after the review

`aether ui -admin` lets a browser session create agents, workflows, and MCP
servers, which can run programs. It is off by default and was **not** part of
the review above.

Also added since, and **not reviewed by a person** (2026-12-22):

-   **Across accounts:**
    -   `/v1/accounts/{account}/...` lets admins reach another account's
        workflows; it is an allow-list of routes.
    -   `/v1/asked` lets a named person answer a step and see only the
        question; it serves only decision and answer.
    -   Both are checked by `api.MayAnswer`, and audited.
-   **File search:**
    -   An index of chosen folders lives in each account's database, and graph
        files sit beside it.
    -   Secrets and hidden files are never indexed, and searches are filtered
        by the agent's folders at search time.
    -   A cloud embedding model (Gemini) sends a folder's text to Google; only
        admins may choose one, and it is audited.
-   **Web page watches:** one approval covers a bounded watch, with the agent's
    sites and public addresses only.
-   **Replay:** runs a case in a throwaway database with recorded tool results.
    `POST /v1/replay` with a model does call that model.
-   **Mail and calendar** (admins' agents only): sending mail through the Mail
    app after an approval of the exact message, and changing or deleting events
    after an approval that holds the event's state.
-   **Reading mail over IMAP** (`internal/imap`): a hand-written client for
    Gmail, over TLS, with the owner's app password from the Keychain. It has no
    command that changes mail and opens the inbox read-only, but the app
    password itself could do more. The parsers of a server's replies and of a
    mail's MIME parts take hostile input; they are bounded and were fuzzed.
-   **The outside-text guard:** a run that has read mail, a page, an MCP
    reply or a past run asks before any call that is not quiet. It does not
    mark which words came from outside, and treats the owner's files as
    trusted.
-   **Approval rules and expiry:** rules approve calls without asking for 30
    days (never sending or deleting, never in a run holding outside text);
    unanswered approvals are denied after an hour.
-   **Telegram:** the daemon polls Telegram with the owner's bot token (from
    the Keychain) and acts on taps from the one chat paired by a code. Short
    lines leave the Mac; sending and deleting cannot be approved there.
    Anyone in the owner's Telegram account can approve what the phone may.
-   **Documents in search:** PDFs and Word files are parsed by macOS's PDFKit
    and `textutil` in the sandbox, with no network and only the document's
    folder readable.

## Not fixed: limits to know

-   Commands, Python tools, and MCP servers run in a macOS sandbox
    (`internal/sandbox`, `sandbox-exec`). None can read or write Aether's data
    folder or the places credentials are kept (SSH and GPG keys, the Keychains,
    cloud and registry logins), and each writes only in its own folders, the
    temporary folders, and caches: a command in its folder, a Python tool in its
    agent's change folders, an MCP server in folders named on its command line.
    Commands reach only this Mac; a Python tool reaches other computers only if
    its agent may use web sites, and then any of them (the sandbox cannot narrow
    it to those sites); MCP servers may reach any. None can have a program
    outside the sandbox act for it: opening or scripting apps, starting jobs,
    changing settings, socket files (an SSH agent, Docker), the clipboard,
    terminals, and stopping other programs are all refused. Everything else a
    sandboxed program does runs as you, and reads of other files are allowed.
-   A sandboxed program can read the variables other programs of yours were
    started with, as any program of yours can: macOS has no sandbox rule against
    it. So keep API keys in the Keychain rather than in `GROQ_API_KEY` or
    `GEMINI_API_KEY`. The secrets of an MCP server are given to it as variables,
    and are visible in this way while it runs.
-   `sandbox-exec` is deprecated by Apple, though still shipped; if it goes,
    these programs are refused rather than run unsandboxed.
-   Only paths visible at registration are protected. Code that a tool imports
    from elsewhere (an editable package, a `go.mod` replace), or a file created
    later, is not.
-   If the daemon is killed, a running command may carry on. The call is
    recorded as `UNKNOWN`.
-   An approval is only as good as the reading of it. Long changes need
    scrolling.
-   No dependency audit, fuzzing, or review by a person has been done.
