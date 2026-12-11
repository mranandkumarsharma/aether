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

## Not fixed: limits to know

-   Python tools, MCP servers, and commands are **not sandboxed**. Anything
    running as you can read the token and your Keychain items.
-   Only paths visible at registration are protected. Code that a tool imports
    from elsewhere (an editable package, a `go.mod` replace), or a file created
    later, is not.
-   If the daemon is killed, a running command may carry on. The call is
    recorded as `UNKNOWN`.
-   An approval is only as good as the reading of it. Long changes need
    scrolling.
-   No dependency audit, fuzzing, or review by a person has been done.
