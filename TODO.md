# TODO

Planned improvements that are not done yet.

- **Limit failed logins per IP address** as well, next to the limit per username
  ([throttle.go](internal/controllers/throttle.go)). This needs the real client address behind a
  reverse proxy (`X-Forwarded-For`, trusted only from a configured proxy); without it everybody
  behind the proxy would share one limit.
- **`__Host-` prefix for the session and CSRF cookies**, so that a sibling subdomain cannot set
  them. This requires HTTPS (the `Secure` flag) and logs everybody out once, so it waits for a
  release that requires HTTPS.
- **TOTP (two-factor authentication) for local accounts**, at least for administrators. Until
  then, use an identity provider (OIDC or SAML) with MFA for administrators.
- **Backup only role**, rename the backupper role to backup-and-restore and create a new backupper role for backup only
- **Filtered restrore role**, a new role to allow selected users to restore patrial backups. For example only their own home dir in a full backup.
- **Configurable job timeout per backup plan**, with separate values for the initial backup and
  regular backups. Now every job is cut off after a fixed 24 hours (`jobTimeout` in
  [scheduler.go](internal/scheduler/scheduler.go)), so a first backup of a large data set over a
  slow link fails with "context deadline exceeded" and only finishes over several runs via
  borg's checkpoints. The initial timeout applies as long as the repository holds no completed
  archive of the client. Consider a button to cancel a running job as well, so that a long or
  missing timeout does not leave a hung job holding the system.
- ** Scheduled restore ** automatically restore a file or multiple files to a fixed locaion
- ** Scheduled diff ** automatically email a diff of the last two backups
- ** API ** create an API for a mobile App
- ** Mobile app ** to backup and restore

