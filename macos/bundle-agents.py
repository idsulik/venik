"""Embed the current user's Venik jobs in a private copy before signing."""
import plistlib
import sys
from pathlib import Path


def embed(app, source):
    agents = app / "Contents/Library/LaunchAgents"
    agents.mkdir(parents=True, exist_ok=True)
    for job, command in (("snapshot", ["schedule", "run"]), ("watch", ["watch", "check"])):
        label = "com.venik." + job
        path = source / (label + ".plist")
        if not path.exists():
            continue
        config = plistlib.loads(path.read_bytes())
        args = config["ProgramArguments"]
        if (config["Label"] != label or args[1:3] != command or
                Path(args[0]).name != "venik" or "Program" in config):
            raise ValueError(f"Unexpected Venik agent: {path}")
        config["Label"] = "io.github.idsulik.venik." + job
        config["BundleProgram"] = "Contents/Helpers/venik"
        args[0] = "venik"
        (agents / (config["Label"] + ".plist")).write_bytes(plistlib.dumps(config))


if __name__ == "__main__":
    source = Path(sys.argv[2]) if len(sys.argv) > 2 else Path.home() / "Library/LaunchAgents"
    embed(Path(sys.argv[1]), source)
