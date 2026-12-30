# Security policy

## Supported versions

Security fixes go into the latest release only. Machines in the default update mode take it at their next daily
check, except a release that needs all services to stop, that an installed extension does not run on, or that needs a
newer Claude Code than is used while none comes along: `nestbox version` and the event `nestbox_update_waiting` say so,
and it waits for `nestbox update` or until the reason is gone. You can also run that at any time, or install the latest
release from the
[Releases](https://github.com/KitSprout/nestbox/releases/latest) page.

## Reporting a vulnerability

Please report a vulnerability privately through GitHub: on this repository's **Security** tab, choose **Report a
vulnerability**. Do not open a public issue, pull request or discussion for it.

Include what you found, the Nestbox version (`nestbox version`), the operating system, the Claude Code version, and the
steps that show it. You will get an answer in the private report. Once a fix is released, the report is published as a
security advisory, crediting you if you wish.

## Scope

Nestbox runs on your own machine under your own account (as root where the platform runs services as root) and
starts Claude Code's Remote Control servers for the folders you choose. In scope: the program itself, its installer
(`install.sh`), its release files and how a machine checks them before use, and the confirmations Nestbox requires
before changing a folder's settings.

Out of scope: Claude Code, the Claude app and Anthropic's services (report those to Anthropic); anything a program or
person that can already run commands as you can do; and what you allow Claude Code to do inside a folder you added.
