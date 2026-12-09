# Security Policy

## Supported Versions

Fathom is currently in pre-1.0 active development (`main` branch). Security fixes are applied to `main` and tagged in the next minor/patch release.

## Reporting a Vulnerability

Please **do not** open a public issue for security vulnerabilities.

Report vulnerabilities privately to the repository owner (`crueber`) via Forgejo private security reporting or direct contact listed on the maintainer's profile. Include:

- Affected endpoint, template, or package
- Steps to reproduce or proof-of-concept request
- Impact assessment and suggested remediation (if known)

## Response Window

- **Acknowledgement:** Within 72 hours
- **Triage & reproduction:** Within 7 days
- **Remediation & coordinated disclosure:** Target 30 days for confirmed high/critical issues

## Security Scope

Key trust boundaries in Fathom include:

- Public collection endpoints (`/api/send`, `/api/batch`, `/api/record`, `/p/{slug}`, `/q/{slug}`) accepting untrusted traffic
- Browser session cookies (`HttpOnly`, `Secure`, `SameSite=Lax`), CSRF protection, and 2FA/TOTP flows
- Personal API key authentication (`Authorization: Bearer`) and RBAC enforcement
- Public share tokens and XSS-safe HTML/SVG/template rendering (especially custom event payloads, error stack traces, and `rrweb` replay payloads)
- Tracker script (`script.js`) and recorder script (`recorder.js`) execution in third-party sites
