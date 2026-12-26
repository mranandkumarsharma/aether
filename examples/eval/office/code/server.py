"""The order service. Settings of an environment replace the default ones."""

import json
import os
import pathlib


def settings():
    everything = json.loads(pathlib.Path("settings.json").read_text())
    chosen = dict(everything["default"])
    chosen.update(everything.get(os.environ.get("ORDER_ENV", "default"), {}))
    return chosen


def main():
    now = settings()
    print(f"order service on port {now['port']}, {now['retries']} retries")


if __name__ == "__main__":
    main()
