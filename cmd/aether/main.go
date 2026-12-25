// Command aether is the CLI client for the Aether daemon.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"
)

const usage = `usage:
  aether agent create -name NAME -model PROVIDER:MODEL [-instructions TEXT]
                      [-tools list_files,read_file,search_files,search_index,write_file]
                      [-allow DIR ...] [-allow-write DIR ...] [-allow-host HOST ...]
                      [-command NAME="PROG ARGS" -command-dir DIR] [-skills DIR]
                      [-mcp SERVER/TOOL ...]
  aether agent list
  aether agent remove NAME
  aether run AGENT_NAME INPUT
  aether eval [-agent NAME ...] [-repeat N] [-json FILE] SUITE.json
  aether eval search [-json FILE] SUITE.json
  aether index add FOLDER [-embedder PROVIDER:MODEL] | list | remove SOURCE_ID | scan
  aether index model SOURCE_ID PROVIDER:MODEL|off
  aether search "WORDS"
  aether case save EXECUTION_ID [FILE.json]
  aether case check FILE.json|FOLDER ...
  aether case try FILE.json PROVIDER:MODEL
  aether ui [-print] [-admin]
  aether doctor
  aether version
  aether user list
  aether user add [-admin] [-password-stdin] NAME
  aether user passwd [-password-stdin] NAME
  aether user disable|enable|remove NAME
  aether user role NAME admin|member
  aether service install [-public-url URL] [-print] | uninstall | status
  aether mcp add NAME [-read-only TOOL] [-secret VAR=KEYCHAIN_ITEM] -- PROGRAM ARGS...
  aether mcp list
  aether mail check
  aether telegram pair | status | unpair
  aether rule list | add TOOL [-agent NAME] [-site HOST] | remove RULE_ID
  aether mcp tools NAME
  aether mcp remove NAME
  aether workflow list
  aether workflow timers WORKFLOW_NAME
  aether workflow export WORKFLOW_NAME
  aether workflow nodes
  aether workflow add FILE.json
  aether workflow run WORKFLOW_NAME INPUT
  aether workflow approve|deny RUN_ID STEP_ID
  aether workflow answer RUN_ID STEP_ID ANSWER
  aether workflow retry RUN_ID
  aether workflow hook-secret WORKFLOW_NAME TRIGGER_ID
  aether memory list AGENT_NAME
  aether memory forget MEMORY_ID
  aether execution list
  aether execution inspect EXECUTION_ID
  aether execution watch EXECUTION_ID
  aether execution cancel EXECUTION_ID
  aether backup FILE
  aether history delete -older-than DAYS [-yes]
  aether approval list EXECUTION_ID
  aether approval approve APPROVAL_ID
  aether approval deny APPROVAL_ID
  aether tool resolve INVOCATION_ID succeeded|failed`

const (
	requestTimeout   = 10 * time.Second
	pollInterval     = 200 * time.Millisecond
	maxResponseBytes = 16 << 20
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "aether:", printable(err.Error()))
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	command := strings.Join(args[:min(len(args), 2)], " ")
	switch {
	case command == "mcp add" && len(args) > 3:
		return addServer(ctx, args[2], args[3:])
	case command == "mcp list" && len(args) == 2:
		return listServers(ctx)
	case command == "mcp tools" && len(args) == 3:
		return listServerTools(ctx, args[2])
	case command == "mcp remove" && len(args) == 3:
		return removeServer(ctx, args[2])
	case command == "workflow list" && len(args) == 2:
		return listWorkflows(ctx)
	case command == "workflow export" && len(args) == 3:
		return exportWorkflow(ctx, args[2])
	case command == "workflow timers" && len(args) == 3:
		return showTimers(ctx, args[2])
	case command == "workflow retry" && len(args) == 3:
		return retryRun(ctx, args[2])
	case command == "workflow answer" && len(args) == 5:
		return answerStep(ctx, args[2], args[3], args[4])
	case command == "workflow hook-secret" && len(args) == 4:
		return newHookSecret(ctx, args[2], args[3])
	case command == "workflow nodes" && len(args) == 2:
		return listNodes(ctx)
	case command == "workflow add" && len(args) == 3:
		return addWorkflow(ctx, args[2])
	case command == "workflow run" && len(args) == 4:
		return runWorkflow(ctx, args[2], args[3])
	case (command == "workflow approve" || command == "workflow deny") && len(args) == 4:
		return decideStep(ctx, args[2], args[3], args[1])
	case len(args) == 1 && args[0] == "version":
		return printVersion(ctx)
	case len(args) == 1 && args[0] == "doctor":
		return doctor(ctx, os.Stdout)
	case len(args) >= 1 && args[0] == "index":
		return runIndex(ctx, args[1:])
	case len(args) == 2 && args[0] == "search":
		return runSearch(ctx, args[1])
	case len(args) >= 1 && args[0] == "case":
		return runCase(ctx, args[1:])
	case len(args) >= 2 && args[0] == "eval" && args[1] == "search":
		return runEvalSearch(ctx, args[2:])
	case len(args) >= 1 && args[0] == "eval":
		return runEval(ctx, args[1:])
	case len(args) >= 1 && args[0] == "ui":
		return openDashboard(ctx, args[1:])
	case len(args) >= 1 && args[0] == "user":
		return runUser(ctx, args[1:])
	case len(args) >= 1 && args[0] == "rule":
		return runRule(ctx, args[1:])
	case len(args) >= 1 && args[0] == "mail":
		return runMail(ctx, args[1:])
	case len(args) >= 1 && args[0] == "telegram":
		return runTelegram(ctx, args[1:])
	case len(args) >= 1 && args[0] == "service":
		return runService(args[1:])
	case command == "agent create":
		return createAgent(ctx, args[2:])
	case command == "agent remove" && len(args) == 3:
		return removeAgent(ctx, args[2])
	case command == "agent list" && len(args) == 2:
		return listAgents(ctx)
	case len(args) == 3 && args[0] == "run":
		return runAgent(ctx, args[1], args[2])
	case command == "memory list" && len(args) == 3:
		return listMemories(ctx, args[2])
	case command == "memory forget" && len(args) == 3:
		return forgetMemory(ctx, args[2])
	case command == "execution list" && len(args) == 2:
		return listExecutions(ctx)
	case command == "execution inspect" && len(args) == 3:
		return inspect(ctx, args[2])
	case command == "execution watch" && len(args) == 3:
		return watch(ctx, args[2])
	case command == "approval list" && len(args) == 3:
		return listApprovals(ctx, args[2])
	case (command == "approval approve" || command == "approval deny") && len(args) == 3:
		return decide(ctx, args[2], args[1])
	case command == "tool resolve" && len(args) == 4:
		return resolve(ctx, args[2], args[3])
	case len(args) == 2 && args[0] == "backup":
		return backup(ctx, args[1])
	case command == "history delete":
		return deleteHistory(ctx, args[2:])
	case command == "execution cancel" && len(args) == 3:
		return cancelExecution(ctx, args[2])
	}
	return errors.New(usage)
}
