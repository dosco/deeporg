---
name: deeporg-deploy
description: Plan, configure, or troubleshoot a DeepORG 4 server deployment and recurring schedules on a local machine, Docker, Cloud Run, AWS ECS, Cloudflare, Azure Container Apps, or Kubernetes. Use for installation storage, setup, scale-to-zero, and checking that a scheduled watch actually runs.
---

# Deploy DeepORG

Ask where the user wants to run DeepORG if they have not specified. For a local trial, use the native CLI on loopback and offer the sample data during setup. For a team deployment, confirm the hosting platform, target account and expected costs before creating resources or changing live infrastructure. Establish where the installation store and source databases will live, whether compute stays awake between requests, and whether users need continuous data-change watches.

Check the installed version with `deeporg version`. If the native CLI is missing, use the [official installation instructions](https://deeporg.io/start/install/#install-the-cli). For external scheduling, use a release that provides `deeporg tick`.

## Store, start, and sign in

- Set `DEEPORG_STORE` to a persistent SQLite file for one host or to a writable PostgreSQL, MySQL, or MariaDB database for ephemeral hosts and independent replicas. The installation store holds accounts, settings, schedules and execution state. Business sources are configured separately in Setup. Use one store per installation. DeepORG 4 needs a fresh store when coming from v3. [Production configuration](https://deeporg.io/configure/environment-production/), [account migration](https://deeporg.io/start/accounts/#starting-fresh-with-deeporg-4).
- Generate `DEEPORG_SECRET_KEY` once with `openssl rand -hex 32` and supply the same value on every start, replica and scheduled job. Keep it in a secret manager and retain it with the store backup. Use separate credentials for the installation store and business sources. Start with read-only source access when the work only reads data.
- Start the binary with `deeporg serve` or use a pinned tag of the `dosco/deeporg` server image. The binary defaults to loopback and the server image defaults to `0.0.0.0:8080`. Match `DEEPORG_LISTEN` to the platform's ingress port when needed. Put shared deployments behind HTTPS.
- Check that the server responds on the intended local or HTTPS URL. Direct the user to the setup link the server printed so they can create the admin login, choose data and verify a read in their browser. Treat that link as a credential and keep it out of shared logs and chat transcripts. The user can configure a model in Setup when they want agent routines. [Setup walkthrough](https://deeporg.io/start/deploy/).

## Choose what wakes scheduled work

| Deployment behavior | DeepORG configuration |
| --- | --- |
| At least one running process gets CPU between requests | Leave `DEEPORG_SCHEDULER_MODE` unset or set it to `internal`. The built-in scheduler handles time-based work. |
| All processes can stop or lose CPU outside requests | Set `DEEPORG_SCHEDULER_MODE=external` on every serving replica and add one external trigger per installation. |
| The installation already uses distributed Redis workers | Keep a worker running. The Redis queue depends on a consumer to dispatch work. Use either the Redis task queue or external ticks for an installation. |

With external scheduling, leave `DEEPORG_TASK_QUEUE` unset. Keep watches enabled with `watches.runner: all`. Keep each watch's time zone and recurrence in DeepORG. A single trigger, typically every minute, checks all due work. It can use either path.

- **HTTP.** Send an empty `POST /internal/deeporg/tick` with `X-DeepORG-Tick-Token` over HTTPS. Inject a separate secret of at least 32 characters as `DEEPORG_SCHEDULER_TICK_TOKEN` on the receiver and use it as the header value at the caller. Keep any platform-level authentication in place. Allow for cold start and the work done in the request. DeepORG gives the tick up to 15 minutes.
- **Job or cron.** Run `deeporg tick` with the serving release, store, installation key and source connectivity. For the server image, pass `tick` as an argument to its existing entrypoint. For CLI-only scheduling leave the HTTP tick token unset.

A delayed pass can catch one overdue occurrence per watch and then advance its schedule. A subscription that watches data changes between requests still needs an active process. [Scheduler configuration and GraphQL example](https://deeporg.io/configure/environment-production/#external-scheduling).

## Platform choices

### Local, VM, or Docker

Use the built-in scheduler while the process stays running. For Docker on a single host, mount a durable writable volume at `/home/nonroot` for the default SQLite store. A host cron or systemd timer can run `deeporg tick` against the same SQLite file if the HTTP process is stopped. Supply the same absolute store path and secrets to that job. The machine must be awake for the timer to run.

### Google Cloud Run

- For the built-in scheduler, set a minimum of one serving instance **and** instance-based billing so CPU is available between requests. Request-based billing allocates CPU during requests. Match the ingress port, typically 8080. [Billing settings](https://docs.cloud.google.com/run/docs/configuring/billing-settings#background-execution-considerations), [container contract](https://docs.cloud.google.com/run/docs/container-contract).
- For scale-to-zero, use Cloud Scheduler to invoke the HTTP path. For a Cloud Run service protected by IAM, also use OIDC with a service account that can invoke it and use the base service URL as the audience. To allow DeepORG's full budget, set both request and scheduler attempt timeouts above 15 minutes. Cloud Scheduler can also start a Cloud Run Job that runs `deeporg tick` and needs no HTTP tick route. [Authenticated HTTP target](https://docs.cloud.google.com/run/docs/triggering/using-scheduler), [scheduled jobs](https://docs.cloud.google.com/run/docs/execute/jobs-on-schedule).

### AWS ECS and Fargate

- An ECS service with a desired count of at least one can run the built-in scheduler. Back it with a shared store such as RDS PostgreSQL. Inject the store URL and key from Secrets Manager or Parameter Store. [ECS scheduling](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/scheduling_tasks.html), [ECS secrets](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/specifying-sensitive-data.html).
- For a separate clock, use EventBridge Scheduler to start a one-shot Fargate task that runs `deeporg tick`. Use the service's store, database network access and secret references. Turn the flexible time window off when minute-level timing matters. Check the task's exit code and logs in addition to checking that the scheduler launched it. You can also use this pattern while serving requests elsewhere. [Schedule ECS tasks](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/tasks-scheduled-eventbridge-scheduler.html).

### Cloudflare

- A Worker Cron Trigger can wake a DeepORG origin over HTTPS. Use its `scheduled()` handler to await the HTTP tick, keep the token in a Worker secret and report any response other than `204` as a failed invocation. Cron runs in UTC and has a 15-minute wall time. Leave headroom for cold starts and transit. For work that may exhaust that budget, use a scheduled job that can wait for the CLI pass to finish. [Cron Triggers](https://developers.cloudflare.com/workers/configuration/cron-triggers/), [Worker secrets](https://developers.cloudflare.com/workers/configuration/secrets/), [Worker limits](https://developers.cloudflare.com/workers/platform/limits/#duration).
- To host DeepORG on Cloudflare, evaluate Containers for the Linux image. A Worker can route through a Durable Object to the container port and use the same external tick. The default container disk is ephemeral. Keep the installation store in a reachable external database and verify connectivity after the container sleeps and restarts. [Container lifecycle](https://developers.cloudflare.com/containers/concepts/architecture/), [container API](https://developers.cloudflare.com/containers/api/durable-object-container/).

### Azure Container Apps or Kubernetes

- For Azure, run the image as a Container App and use a scheduled Container Apps Job with the `tick` argument for external scheduling. Job cron is in UTC. Set the job timeout and check execution history. [Azure Container Apps Jobs](https://learn.microsoft.com/en-us/azure/container-apps/jobs).
- In Kubernetes, a Deployment with an active replica can use the built-in scheduler. For external scheduling, use one CronJob per installation and pass `args: ["tick"]` to the server image. Use `concurrencyPolicy: Forbid` to skip a scheduled start while the previous job is still active. Check the Job result in the cluster. [Kubernetes CronJob](https://kubernetes.io/docs/concepts/workloads/controllers/cron-jobs/).

## Verify the deployment

1. Check `/health`, then sign in and run a read under a regular account. A new installation can return HTTP 200 with `Waiting for setup`, so a healthy probe alone does not verify setup.
2. Create a disposable Inbox watch due in the next few minutes. Check `next_fire_at` and the event or Inbox entry. For the internal scheduler, leave the service free of requests until the watch is due. For external mode, verify an actual provider invocation and a subsequent successful pass after an idle or restart period. An HTTP `204` or job exit zero verifies the pass. Read the event to verify delivery.
3. For an HTTP tick, a missing or incorrect token returns `401`. Check the route, mode and token setup for `404`. For `503`, inspect the startup and tick logs for store readiness, timeout or an overlapping pass. Keep credentials out of logs. Remove the disposable watch and monitor future scheduled invocations and their delivery results.
