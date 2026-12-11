"""The @tool decorator, which describes a Python function to Aether."""

import inspect
import types
import typing

_KINDS = {str: "string", int: "integer", float: "number", bool: "boolean"}


def _kind(annotation):
    """Returns the parameter type and whether None is allowed."""
    if typing.get_origin(annotation) in (typing.Union, types.UnionType):
        options = [a for a in typing.get_args(annotation) if a is not type(None)]
        if len(options) == 1 and options[0] in _KINDS:
            return _KINDS[options[0]], True
        return None, False
    return _KINDS.get(annotation), False


def _describe(function, read_only, timeout):
    name = function.__name__
    if inspect.iscoroutinefunction(function) or inspect.isgeneratorfunction(function):
        raise TypeError(f"tool {name!r}: async and generator functions are not supported")
    description = inspect.getdoc(function)
    if not description:
        raise TypeError(f"tool {name!r} needs a docstring; the model uses it to decide when to call it")
    if not 1 <= timeout <= 300:
        raise ValueError(f"tool {name!r}: timeout must be 1 to 300 seconds")
    hints = typing.get_type_hints(function)
    parameters = []
    for parameter in inspect.signature(function).parameters.values():
        if parameter.kind not in (parameter.POSITIONAL_OR_KEYWORD, parameter.KEYWORD_ONLY):
            raise TypeError(f"tool {name!r}: *args, **kwargs and positional-only parameters are not supported")
        kind, optional = _kind(hints.get(parameter.name))
        if kind is None:
            raise TypeError(f"tool {name!r}: parameter {parameter.name!r} must be typed as str, int, float or bool")
        required = parameter.default is parameter.empty
        if optional and required:
            raise TypeError(f"tool {name!r}: optional parameter {parameter.name!r} needs a default")
        parameters.append({"name": parameter.name, "type": kind, "required": required})
    return {
        "name": name,
        "description": description,
        "parameters": parameters,
        "read_only": read_only,
        "timeout_seconds": timeout,
    }


def tool(function=None, *, read_only=False, timeout=30):
    """Marks a function as a tool. The function itself is unchanged.

    A tool needs the user's approval before every call, and is never repeated
    automatically, unless read_only=True. Mark a tool read-only only if running
    it again is harmless. Arguments come from a model: treat them as untrusted.
    """

    def mark(f):
        f.__aether_tool__ = _describe(f, read_only, timeout)
        return f

    return mark if function is None else mark(function)
