# Experiment

The probe builds on z/OS and exercises `New`, `Run`, `Exec`, `ADDRESS TSO`,
and the `IRXEXCOM` error path after `IRXEXEC` returns.

Set up a z/OS Go 1.27 or later environment with your site's usual method,
then run:

```sh
go build -o /tmp/go-rexx-experiment ./cmd/experiment
/tmp/go-rexx-experiment
```
