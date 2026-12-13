from pathlib import Path
import sys
sys.path.insert(0, str(Path(__file__).resolve().parent))
from harbor.cli.main import app
if __name__ == "__main__":
    sys.exit(app())
