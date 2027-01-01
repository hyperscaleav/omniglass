# Security policy

If you find a vulnerability in Omniglass, tell us in private. What the project scans and what
blocks a merge are on the docs site:
[Security](https://docs.omniglass.hyperscaleav.com/deployment/security/).

## Report a vulnerability

Use GitHub's private vulnerability reporting:
**[report a vulnerability](https://github.com/hyperscaleav/omniglass/security/advisories/new)**
(or open this repository's **Security** tab and choose **Report a vulnerability**). Only you and the
maintainers can read the report.

Do not put a vulnerability in a public issue, pull request, discussion, commit or chat.

A useful report says:

- the version or commit you tested;
- what an attacker needs first (no account, a viewer, an admin, access to the network);
- the steps to reproduce it, and what happens;
- what you think the harm is.

## Supported versions

| Version | Security fixes |
|---|---|
| The newest [release](https://github.com/hyperscaleav/omniglass/releases) and `main` | Yes |
| Any older release | No. Upgrade to the newest release. |

A fix ships in the next release. There are no backports. Omniglass is pre-production software until
`1.0`.

## What to expect

These are targets, not a guarantee:

| Step | Target |
|---|---|
| We say we got your report | within 7 days |
| We say whether we can reproduce it, and how bad we think it is | within 14 days |
| We tell you where the fix stands | at least every 14 days until it is closed |

Please keep the report private until a release has the fix, or until we agree a date with you.
There is no bug bounty.

## Scope

In scope:

- the code in this repository: the server, the outpost, the CLI, the API and the console;
- the release binaries and container images the project publishes;
- the Helm chart;
- the workflows that build, test and release the project.

Out of scope:

- a limit the docs already state (for example, the console and API have no built-in TLS);
- a flaw in a dependency that Omniglass cannot be made to reach (report it to that project);
- a hole in the lab or the simulator, which are for learning and testing, unless it reaches beyond
  them (for example, into the machine that runs them);
- flooding a server until it stops answering;
- scanner output with no working example;
- tricking people (phishing and other social engineering).

Test only an install you run yourself.
