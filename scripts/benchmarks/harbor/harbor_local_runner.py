from pathlib import Path
import os
import sys

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

if __name__ == "__main__":
    if os.environ.get("AIDE_TERMINAL_BENCH") == "1":
        # Harbor invokes the custom agent from a non-interactive execution
        # context. Collect the local AIDE authorization password before the
        # trial starts, while the runner still has its controlling terminal.
        # The adapter keeps it only in its process-local module state.
        from aide_terminal_bench import _password

        _password()

    from harbor.cli.main import app

    sys.exit(app())
