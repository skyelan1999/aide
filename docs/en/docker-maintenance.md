# Aide runtime maintenance

[简体中文](../docker-maintenance.md) · [English documentation](README.md)

Open Aide Settings → System → Runtime maintenance to stop Aide, clean this installation's Docker environment, clear build cache, clean and rebuild a source installation, or verify the environment. Stop and cleanup actions require host confirmation. Verification is read-only and displays its results in Settings.

Maintenance logs are in `.aide-data/storage/data/local-mounts/maintenance.log`. On Windows, see `.aide-data/native/maintenance-worker.log` and `launcher.log`.

Stopping interrupts running tasks and calls and stops this installation's services and registered host components. Data and images are retained. The manual-stop marker prevents the watcher from restarting the service until the next normal start.

Docker environment cleanup verifies ownership before removing this installation's containers, networks, unshared images and dedicated builder. Workspaces, volumes, configuration and offline archives are preserved.

Build-cache cleanup runs against the current Docker engine's default builder. Unused cache shared with other projects can be removed, making future builds slower. Containers, images and volumes are preserved. Maintenance does not start Docker when it is unavailable.

Command-line operations remain available through `bash scripts/aide.sh ACTION` on POSIX or `aide-launcher.exe ACTION` on Windows. Use `stop`, `docker_clean`, `clean-cache`, `clean` or `verify` for ACTION. Clean and rebuild is available for source installations and interrupts running tasks and calls.
