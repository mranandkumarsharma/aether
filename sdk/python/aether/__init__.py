"""Python SDK for the Aether agent runtime. It talks to the local daemon."""

from .agent import Agent, Execution, Result, ask_in_terminal
from .chat import Chat
from .client import Client
from .errors import (
    AetherError,
    ApprovalRequired,
    ExecutionError,
    ExecutionFailed,
    ExecutionTimeout,
    RecoveryRequired,
    ToolError,
)
from .tools import tool
from .workflow import Workflow, WorkflowRun, answer_in_terminal

__version__ = "0.2.0"

__all__ = [
    "AetherError",
    "Agent",
    "ApprovalRequired",
    "Chat",
    "Client",
    "Execution",
    "ExecutionError",
    "ExecutionFailed",
    "ExecutionTimeout",
    "RecoveryRequired",
    "Result",
    "ToolError",
    "Workflow",
    "WorkflowRun",
    "answer_in_terminal",
    "ask_in_terminal",
    "tool",
]
