"""Errors raised by the SDK."""


class AetherError(Exception):
    """The daemon could not be reached, or refused a request."""

    def __init__(self, message, *, status=None, code=None):
        super().__init__(message)
        self.status = status
        self.code = code


class ExecutionError(AetherError):
    """An execution ended without completing, or is waiting for a person."""

    def __init__(self, message, execution_id):
        super().__init__(message)
        self.execution_id = execution_id


class ExecutionFailed(ExecutionError):
    """The execution failed or was cancelled."""


class ApprovalRequired(ExecutionError):
    """A change is waiting for approval and nothing here could ask."""

    def __init__(self, message, execution_id, approval):
        super().__init__(message, execution_id)
        self.approval = approval


class RecoveryRequired(ExecutionError):
    """The outcome of a change is unknown and a person must check it."""


class ExecutionTimeout(ExecutionError):
    """Waiting timed out. The execution was not cancelled."""


class ToolError(Exception):
    """Raise from a tool to report a failure after which nothing changed.

    For a tool that is not read-only, any other exception leaves the outcome
    unknown, and a person has to check what happened.
    """
