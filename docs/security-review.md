# Security reviews

## First review, 2026-12-11

Two AI reviewers with no prior context attacked the code with proof-of-concept
tests. **This is not an independent human audit.** All findings below were
fixed, with regression tests, except where stated.

### Fixed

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

### Added after the first review

`aether ui -admin` lets a browser session create agents, workflows, and MCP
servers, which can run programs. It is off by default and was **not** part of
the review above.

Also added since (2026-12-22), and **not reviewed by a person**:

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

## Second review, 2026-12-26

An AI read all of the code: the daemon, the command line, the page, the Python
SDK and the scripts, including what was added after the first review. **This is
not an independent human audit either.** Each bug below has a regression test.
Many more that are not about security were fixed on the way; the commits of that
day name them.

| Severity | Finding | Fix |
| -------- | ------- | --- |
| High | A sandboxed program could ask one outside the sandbox to act for it: open an app, change another app's settings, use a socket file, type into a terminal. `run_python` runs the model's own code without asking, so this went round approval | The sandbox refuses all of these |
| High | Sign-in guesses sent at the same moment were not counted, so many got through at once | A try is counted before the password is checked |
| High | A browser session without admin rights could set the owner's first password, and sign in with it as an admin | A first password for an admin's account needs an admin session |
| Medium | Someone signing in after another person in the same browser tab could see that person's file searches, unsaved workflow and, if left on screen, two-step recovery codes | Signing out, or in as someone else, loads the page anew |
| Medium | Text from outside lost its mark when a workflow step was tried again, or when a watched page's text was given to an agent, so a call after it did not ask | The mark stays; calendar events, which others can send, now count as text from outside too |
| Medium | A reminder or event approved for "tomorrow" was made for another day once midnight had passed | An approval names the day, and the call stops if the day has changed |
| Medium | A group chat could be paired with Telegram, so anyone in it could approve | Only a private chat is paired; a group uses the code up |
| Medium | A web request answered with a server error (5xx) was recorded as not done, so it could be sent twice | It is `UNKNOWN`, and a person is asked |
| Medium | An evaluation really changed things when a rule let its agent do so without asking | It refuses such agents |
| Medium | "Needs you" read only the newest 50 runs, so an older one waiting for an answer was not shown | It asks for every run that waits |
| Medium | Text the daemon could be given stopped it, or kept it busy for ever: a number variable of `NaN`, a timer in a zone whose clocks change at midnight, a tool with a mistake in it | Each fails its own step or call; the timer finds its next time |
| Low | The web tools took a private address written inside an IPv6 one (NAT64, 6to4) for a public one | The address inside is checked |
| Low | A person answering a question of another account's run was sent the whole run | They get its ID and state |
| Low | A search passage whose number was used again could show text from another folder | Vectors go with their passages |
| Low | A long path in an approval on the phone could hide its end, or hidden characters | Both ends are shown, and such characters as escapes |
| Low | Entries dated by a wrong clock could make the audit log look tampered with after old ones were removed | Only the oldest entries, in order, are removed |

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
-   A request to a site through a VPN or proxy that gives made-up addresses
    (198.18.0.0/15) is allowed, since such programs give one to every site.
-   No dependency audit or review by a person has been done. Only the parsers of
    mail and of mail servers' replies have been fuzzed.
