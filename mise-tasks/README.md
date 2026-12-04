# Mise file tasks

This directory holds executable file tasks for repository command entry points.
Use an existing mise task before adding a new one.
Add a new entry point as an executable file under `mise-tasks/`; nested paths become colon-separated task names.
Give the file a shebang and configure it with `#MISE` comments when needed.
Do not create one-off scripts for repository commands.
Keep reusable implementation code and tests with the code they support.
`mise-tasks/` is a default mise task directory, so `mise.toml` does not need an include entry.
This README only documents the convention and is not a task.
