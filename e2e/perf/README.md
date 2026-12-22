# Performance benchmarks

Measures one running CalCard server over HTTP and compares two results, for
example two releases on the same machine. It is separate from the functional
suite (`./run`), does not run in CI, and is not a load test: one client sends
one request at a time.

```bash
cd e2e                              # packages: e2e/requirements.txt, see ../README.md
CALCARD_URL=http://192.168.1.10:8081 .venv/bin/python perf/run --database "SQLite, NAS"
.venv/bin/python perf/run compare perf/results/OLD.json perf/results/NEW.json
```

**Only run it against a throwaway server with an empty data directory.** It
creates accounts and thousands of objects and keeps the server busy.

## Comparing v1.2.0 and v1.3.0 on a NAS (SQLite)

Do not use the instance you work with. Run a temporary container per version
next to it; the real data is never touched.

### 1. The two images

| Version | Image |
|---|---|
| v1.2.0 | `herrj/calcard:1.2.0` (tags have no `v`) |
| v1.3.0 | `herrj/calcard:1.3.0` once released. Before that, publish a test tag from `master`: GitHub → Actions → *Docker publish* → version e.g. `1.3.0-rc1`, *set latest* off. |

Do not use `latest` or `dev`: they move. The version you enter is what the
result file reports as server version.

### 2. The two containers

`compose.bench.yml` on the NAS, in a new folder:

```yaml
x-bench: &bench
  ports: ["8081:8080"]
  restart: "no"
  # user: "1026:100"          # if uid 1000 may not write to the folders below

x-env: &env
  CALDAV_DATA_DIR: /data
  CALDAV_RATE_LIMIT_ENABLED: "false"
  CALDAV_REQUEST_TIMEOUT: 300s

services:
  v120:
    <<: *bench
    image: herrj/calcard:1.2.0
    environment: *env
    volumes: ["./data-v120:/data"]
  v130:
    <<: *bench
    image: herrj/calcard:1.3.0
    environment: *env
    volumes: ["./data-v130:/data"]
```

```bash
mkdir data-v120 data-v130 && sudo chown 1000:1000 data-v120 data-v130
```

Both versions read the same variables. What differs from a normal deployment:

| Setting | Benchmark | Why |
|---|---|---|
| `CALDAV_RATE_LIMIT_ENABLED` | `false` | on by default (5000 requests a minute). The benchmark never waits and retries, so it refuses to start while limiting is on |
| `CALDAV_REQUEST_TIMEOUT` | `300s` | default `30s`; an import on a slow disk may take longer |
| `CALDAV_SMTP_HOST` | unset | with SMTP on, new accounts can sign in without confirming their address, so the benchmark works, but each run sends activation mails to `…@example.test`, which bounce |
| `CALDAV_REGISTRATION_DISABLED` | unset | the benchmark registers its own accounts |
| `CALDAV_SETUP_TOKEN` | unset | with a token, registration is refused until the first account is set up |
| `CALDAV_BASE_URL` | unset | only needed for SMTP and OAuth |
| `CALDAV_MAX_REQUEST_SIZE` | unset | the default of 10 MB is enough; the largest request is below 1 MB |
| `CALDAV_DB_HOST` | unset | setting it switches to PostgreSQL |

- **One data directory per version, both empty.** Never start v1.3.0 on the
  directory of v1.2.0: it migrates the data, and v1.2.0 is then no longer
  measured on its own.
- **Run only one of the containers at a time**, and stop your normal instance
  meanwhile if you can. No backup, indexing or media scan during a run.
- **Use the NAS's LAN address and port**, `http://<NAS address>:8081`, not the
  public name. A reverse proxy adds TLS and its own buffering to every request,
  and may refuse long requests or large bodies. The benchmark warns when it
  sees a proxy.
- Run the client on another machine, on a wired connection, always the same one.

### 3. Alternating rounds

Three rounds of each version, taking turns, so that a busy hour of the NAS does
not hit one version only. On the NAS start one container, on the client measure
it, then swap:

```bash
# NAS                                                    # client, in e2e/
docker compose -f compose.bench.yml up -d v120
                    export CALCARD_URL=http://<NAS address>:8081
                    .venv/bin/python perf/run --database "SQLite, NAS" --output perf/results/v120-1.json
docker compose -f compose.bench.yml stop v120
docker compose -f compose.bench.yml up -d v130
                    .venv/bin/python perf/run --database "SQLite, NAS" --output perf/results/v130-1.json
docker compose -f compose.bench.yml stop v130
# … the same for v120-2, v130-2, v120-3, v130-3
```

Check the line `server version …` at the start of each run. Then:

```bash
.venv/bin/python perf/run compare \
  perf/results/v120-1.json,perf/results/v120-2.json,perf/results/v120-3.json \
  perf/results/v130-1.json,perf/results/v130-2.json,perf/results/v130-3.json
```

A NAS is several times slower than a PC, and v1.2.0 much slower than v1.3.0.
Try `--size small --repetitions 3` first to see that everything works, and do
not mix its result with the others.

When finished: `docker compose -f compose.bench.yml down`, then delete the two
data folders.

### PostgreSQL instead

Give each version an **empty database of its own** (`CREATE DATABASE bench_v120;`
and `bench_v130`) and add `CALDAV_DB_HOST`, `CALDAV_DB_PORT`, `CALDAV_DB_USER`,
`CALDAV_DB_PASSWORD` and `CALDAV_DB_NAME` to its environment. Use the same
PostgreSQL server for both and say so in `--database`.

## Options

| Option | Default | |
|---|---|---|
| `--database TEXT` | required | stored in the result; the API does not tell which database it is |
| `--size` | `medium` | `small` 500 events / 250 contacts, `medium` 2000 / 1000, `large` 10000 / 5000 |
| `--repetitions N`, `--warmup N` | 20, 1 | per scenario; the warm-up is not counted |
| `--settle S` | 60 | pause after loading the data, for start-up jobs and database statistics |
| `--timeout S` | 300 | per request |
| `--no-birthdays` | | leave out the birthday section |
| `--label TEXT`, `--output FILE` | | default file: `perf/results/<version>-<time>.json` (git-ignored) |

The target comes from `CALCARD_URL` (environment or `e2e/.env`), like the
functional suite. Exit code: 0 done, 1 a wrong answer or data left behind,
2 the run could not start or the results cannot be compared, 130 interrupted.
A failed or interrupted run writes no result and still removes its accounts.

## What is measured

The time from sending a request to the last byte of its answer. Median and p95
(with 20 repetitions: the second slowest).

- **DAV**: PROPFIND at depth 0 and 1, sync (initial, without changes, after 20
  changes), calendar-query for a month, multiget of 100 objects, GET, PUT.
  Everything twice: with a **bearer token** and with an **app password**. v1.2.0
  runs a slow password check on every app-password request and v1.3.0 remembers
  it for some minutes, so the app-password rows mostly show that one change.
  The bearer rows show the rest. Calendar apps use app passwords.
- **Password check**: the first and second request with a new app password, on
  an account with three. v1.2.0 may check each of them.
- **REST**: calendars, events of a month, upcoming events, contacts, contact
  search, global search, creating an event, updating a contact.
- **Import** of events and contacts, each into a new, empty collection.
- **Birthdays**: only where the version has them, after everything else, with
  an account of their own. They are listed below the table and never compared.

The data is the same for every run: fixed texts and dates, no birthdays. The
result file holds its checksum and all parameters, and `compare` refuses files
that differ in them (`--force` overrides).

Every answer is checked (status, number of objects, the right objects), outside
the measured time. A wrong answer stops the run. One exception: v1.2.0 on SQLite
sometimes answers **500 "database is locked"** (#291). Such a request is not
counted as a time; the repetition is measured again, and the number of 500s is
printed, stored and shown by `compare`. After more than 10 in one scenario the
run stops.

## Reading the comparison

- `~ same`: with several rounds, the ranges of the two versions overlap. With
  one round, the difference is below 1.25x or 2 ms. Requests of a few
  milliseconds easily vary that much, so do not judge them on one round.
- To see how much your machine varies, compare two rounds of the same version.
- The calendar list of v1.3.0 has one entry more, the generated Birthdays
  calendar. `compare` points out such differences in the answers.

## Data left behind

The accounts and all they own are deleted at the end. As with the functional
suite, the server keeps the emptied rows of the deleted accounts, and an SQLite
file does not shrink. Delete the data directory.

## Changing the benchmark

`python -m unittest perf.selftest` (in `e2e/`) tests the checks, the statistics
and `compare` offline. When the data or a scenario changes, raise `REVISION` in
`dataset.py`: old results are then refused.
