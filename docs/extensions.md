# Extensions

An extension lets environments have other primary storage than NFS. It is a program in any
language that says in JSON what to do, and mbx does it: it makes the VMs, runs the scripts
and adds the storage to CloudStack.

mbx finds programs in the directory `extensions` of mbx, and in the one of the setting
`extensions_dir` (default: `~/.config/mbx/extensions`). The name of the file is the name of
the command. It has lowercase letters, digits and dashes.
`examples/extensions/example-nfs` is a small one in Python:

    mkdir -p ~/.config/mbx/extensions
    cp examples/extensions/example-nfs ~/.config/mbx/extensions/
    mbx ext list
    mbx example-nfs create
    mbx deploy mytest --storage example-nfs

## Servers

A storage server is shared by environments, and each gets its own part of it. `create`
makes one in a VM with a reserved address. `connect` uses one that exists, which mbx does
not change or remove. There can be several with `--name`.

`destroy` of an environment removes its part. If the server does not work then, that is
done later: when the server is used or started again, or by `mbx cleanup`.

## Requests

mbx calls `<extension> <action>` with a request on stdin. The extension writes one JSON
object to stdout, and messages for people to stderr. It must end within 10 minutes.

    {"format": 1, "action": "env",
     "server": {"name": "ceph", "address": "172.30.0.2", "created": true, "data": {}},
     "env": {"name": "qa1-mytest-2fcd26d4-kvm", "data": {},
             "hosts": [{"name": "...-host1", "address": "172.30.0.71", "os": "el8", "disk": "/dev/vdb"}]}}

| Action | When | Has | Answer |
|---|---|---|---|
| `info` | often, so it must be fast | | see below |
| `create` | `mbx <extension> create` | `options` | `memory_gb`, `script`, and if needed `disk_gb` and `template` |
| `connect` | `mbx <extension> connect` | `options`, `server` | `data` |
| `check` | before the server is used | `server` | nothing, an `error`, or a `script` for the server that fails |
| `env` | deploy, when CloudStack is installed, and `attach` to an environment that runs | `server`, `env` | `data` and a `script` for the server |
| `host` | after that, for each KVM host | `server`, `env`, `host` | a `script` for the host |
| `pools` | after that | `server`, `env` | `pools` |
| `destroy` | when the VMs of the environment are gone | `server`, `env` | a `script` for the server |

`info` answers:

    {"format": 1, "description": "a Ceph cluster",
     "create": [{"name": "size", "description": "size in GB", "default": "50"}],
     "connect": [{"name": "key", "description": "...", "required": true, "secret": true}],
     "guests": ["el8", "debian"],
     "size": {"description": "the disk of each host", "default_gb": 50}, "host_disk": true}

- Without `create` or `connect`, it cannot do that.
- `guests` are the systems that the KVM hosts can have. EL9 and EL10 are `el8` too, and
  `debian` is Ubuntu.
- `size` lets people choose with `--storage-size` how much an environment gets, which is
  `size_gb` of `env`. Without `default_gb` there is no limit.
- `host_disk` gives each host an extra empty disk of that size. Its device is `disk` of the
  host. Disks of VMs take only the space that is written to them.
- The size of the disk of a server is an option of `create`, which answers `disk_gb`.
- For an option with `secret`, people give a file, and the extension gets what is in it.

`pools` has the primary storage, with the names of `createStoragePool` of CloudStack:

    {"pools": [{"name": "Ceph1", "url": "rbd://...", "provider": "...", "scope": "cluster",
                "tags": "", "details": {"key": "value"}}]}

## Answers

- **Errors:** `{"error": "what is wrong", "fix": "what to do"}`, with any exit code.
- **`script`** runs with bash as root, and `variables` are its environment. On a server it
  runs only if `created` is true. For another server, the extension must do the work itself,
  for example with the API of the server.
- **`data`** is a JSON object that mbx keeps, for the server or for the environment, and has
  in later requests. A script can add to it: write a JSON object to the file `$MBX_RESULT`.
- **Secrets** can be in `data`, `variables` and `pools`, which are only in files that the
  user can read. Do not print them, and do not use `set -x` in a script that has them.
- **`destroy` must work more than once**, and when `env` stopped halfway. After that, `env`
  and `host` can be called again for the same environment.
