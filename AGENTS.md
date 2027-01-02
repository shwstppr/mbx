# For AI agents

`mbx` builds CloudStack packages, makes VMs with CloudStack on this machine, and runs
Marvin tests on them. This file is for agents that use it. `mbx help` and
`mbx <command> --help` have all commands and options.

## Rules

1. **Say who you are**, in every shell that calls mbx:

       export MBX_AGENT=<your name>      # letters, digits, dots, dashes, underscores

2. **Change only what you made.** With `MBX_AGENT` set, mbx refuses the rest with exit
   code 5 (`denied`). Do not work around that: do not unset the variable, and do not use
   `virsh`, `docker` or `rm` on environments. Ask the person.
   Environments of people can be open to you, which their owner decides. Exit code 6
   (`approval_needed`) means that you must ask: tell the person what you want to do and
   why, and give them the command in `fix`. They run it in their own terminal. After
   that run exactly the same command again. An approval is for one run, unless they say
   otherwise. Never approve a request yourself.
3. **Destroy your environments when you are done.** There are limits for all agents
   together, by default 2 environments and 24 GB of memory.
4. **Extend an environment that you still need.** Yours expire after 24 hours by default:
   `mbx expire <environment> 8h`.

What changes the whole machine is for people: `mbx init`, `mbx network set` and all that
needs the old script, such as VMware and XenServer.

## Output

Use `--json`. The result is one JSON document on stdout, and progress goes to stderr. An
error has a `kind`, a `message` and often a `fix`:

    {"format": 1, "error": {"kind": "not_found", "message": "...", "fix": "..."}}

| Exit code | Kind | What to do |
|---|---|---|
| 1 | `failed` | read the message, `step` and `fix`. `mbx test` also gives it when a test fails |
| 2 | `usage` | correct the command |
| 3 | `not_found` | look it up with `mbx --json list` |
| 4 | `conflict` | the state does not allow it now, see `fix` |
| 5 | `denied` | not for agents, or a limit: free something that is yours, or ask |
| 6 | `approval_needed` | ask the person, see rule 2 |
| 130 | `interrupted` | it was stopped |

## Long commands

Builds take half an hour or more, and deploying and launching some minutes each. Run them
in the background and wait in steps:

    id=$(mbx --json --background package --tag 4.22 --distro debian | jq -r .id)
    mbx --json job wait $id --timeout 10m    # exit code 4: it is still running
    mbx job logs $id --tail 50

The output of a job, also its JSON result, is in its log.

## From a branch to test results

    mbx --json list                                     # what exists, and the templates
    mbx --json package --tag 4.22 --distro debian       # or --pr 1234
    mbx --json deploy mytest --type all-in-one --build 4.22 \
        --host-template mbxt-kvm-ubuntu24 --expires 8h  # check first with --dry-run
    mbx --json launch <name from deploy>
    mbx --json test <name> test_service_offerings test_vm_life_cycle
    mbx ssh <VM> tail -n 100 /var/log/cloudstack/management/management-server.log
    mbx --json destroy <name>

Or all of it with one command, which destroys the environment after the report unless you
give `--keep`. Its result has the results of the tests and the directory with all logs:

    mbx --json --background run --tag 4.22 --template mbxt-kvm-ubuntu24 test_vm_life_cycle

- `mbx --json ext list` shows storage servers that `deploy --storage <server>` can use. You can use
  those of others, and remove only your own.
- `mbxt-kvm-el8` needs packages of `--distro el8`, and `mbxt-kvm-ubuntu24` of `debian`.
- An all-in-one box has 12 GB of memory. A management server has 4 GB and a host 8 GB.
- A simulator has no real hosts and needs no VM: build with `--distro simulator`, and
  deploy with `--type simulator`.
- After a failure the environment is kept to look into. Destroy it when you are done.
- Many smoke tests need two hosts and are skipped with one.
- `mbx upgrade <environment> --build <tag>` installs a new build, and `--rollback` undoes it.

## Working on mbx itself

It is written in Go. `cmd/mbx` starts it, `internal/cli` is the command line, and
`internal/core` has the operations. `internal/guest` has the scripts that run in the VMs.
`mbx-legacy` is the old script: new things go into Go.

    go vet ./... && go test ./...
    for t in tests/*-test.sh; do bash $t; done
