# TODO

Planned security improvements that are not done yet.

- **Limit failed logins per IP address** as well, next to the limit per username
  ([throttle.go](internal/controllers/throttle.go)). This needs the real client address behind a
  reverse proxy (`X-Forwarded-For`, trusted only from a configured proxy); without it everybody
  behind the proxy would share one limit.
- **`__Host-` prefix for the session and CSRF cookies**, so that a sibling subdomain cannot set
  them. This requires HTTPS (the `Secure` flag) and logs everybody out once, so it waits for a
  release that requires HTTPS.
- **TOTP (two-factor authentication) for local accounts**, at least for administrators. Until
  then, use an identity provider (OIDC or SAML) with MFA for administrators.
