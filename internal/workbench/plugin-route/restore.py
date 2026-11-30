"""As the caller again: restores the caller's environment and folder, then
runs the program. The state files are removed before anything else."""

import os
import sys


def main():
    state = sys.argv[1]
    try:
        with open(state, "rb") as file:
            raw = file.read()
        with open(state + ".cwd", "rb") as file:
            cwd = file.read()
    finally:
        for path in (state, state + ".cwd"):
            try:
                os.unlink(path)
            except OSError:
                pass
    env = {}
    for entry in raw.split(b"\0"):
        name, sep, value = entry.partition(b"=")
        if sep and name:
            env[os.fsdecode(name)] = os.fsdecode(value)
    try:
        os.chdir(cwd)
    except OSError:
        os.chdir(env.get("HOME", "/"))
    program = sys.argv[2:]
    if not program:
        sys.exit(2)
    try:
        os.execvpe(program[0], program, env)
    except OSError as error:
        print(f"{program[0]}: {error.strerror}", file=sys.stderr)
        sys.exit(127)


main()
