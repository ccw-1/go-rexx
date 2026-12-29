# Experiment

The probe builds on z/OS and exercises `New`, `Run`, `Exec`, `ADDRESS TSO`,
the `IRXEXCOM` error path after `IRXEXEC` returns, and the SDSF `ISFLOG`
host command that reads the system log.

Set up a z/OS Go 1.27 or later environment with your site's usual method,
then run:

```sh
go build -o /tmp/go-rexx-experiment ./cmd/experiment
/tmp/go-rexx-experiment
```
