"""Python SDK for the Aether agent runtime. It talks to the local daemon."""

from .agent import Agent, Execution, Result, ask_in_terminal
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

__version__ = "0.1.0"

__all__ = [
    "AetherError",
    "Agent",
    "ApprovalRequired",
    "Client",
    "Execution",
    "ExecutionError",
    "ExecutionFailed",
    "ExecutionTimeout",
    "RecoveryRequired",
    "Result",
    "ToolError",
    "ask_in_terminal",
    "tool",
]
