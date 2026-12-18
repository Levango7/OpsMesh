#!/usr/bin/env python3
import subprocess
import sys

result = subprocess.run([sys.executable, "scripts/shell-injection-audit.py"], capture_output=True, text=True, cwd="F:/Agent/kilo/workspace/OpsMesh")
print(result.stdout)
print(result.stderr, file=sys.stderr)
sys.exit(result.returncode)