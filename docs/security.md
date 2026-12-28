# Security

Defense in depth across the application, infrastructure, and supply chain, backed by automated scanning on every change.

## Scanning

Run the scanners locally:

```bash
make security         # govulncheck, gosec, pip-audit, bandit, pnpm audit, gitleaks
make scan-images      # Trivy scan of the built container images
make tf-config-scan   # Trivy scan of the Terraform config
```

| Tool | Scope |
| --- | --- |
| govulncheck | Go dependency vulnerabilities |
| gosec | Go static analysis |
| pip-audit | Python dependency vulnerabilities |
| bandit | Python static analysis |
| pnpm audit | npm dependency vulnerabilities |
| gitleaks | Committed secrets |
| Trivy | Container images and Terraform config |

CI runs these in [security.yml](../.github/workflows/security.yml) on every push to `main`, on every pull request, and weekly. Dependabot opens weekly update PRs for Go modules, npm packages, Python packages, GitHub Actions, and Docker base images.

## Application

- **Sign-in:** the email address identifies the account. Use Google for verified Gmail and Workspace addresses, or a single-use email link for any supported address. Links expire after 15 minutes. The API stores only the token hash.
- **Access tokens:** the API issues 15-minute tokens and checks the HS256 signature and expiry on every authenticated request.
- **Refresh tokens:** the browser keeps a 30-day token in a Secure, HttpOnly, SameSite=Strict cookie scoped to `/api`. The API stores its hash and rotates it on refresh. Logout or reuse of a rotated token ends that session. Other sessions keep working.
- **Origin checks:** state-changing requests (POST, PATCH, DELETE) with a mismatched Origin are refused.
- **Security headers:** CSP, HSTS, X-Frame-Options, X-Content-Type-Options, Referrer-Policy, and Permissions-Policy on every response.
- **Limits:** request bodies are capped at 1 MiB. See [abuse response](runbooks/abuse.md#assess) for the rate limits.

The usage meter counts replies saved in the last 24 hours. The owner has an unlimited run budget and the same send rate limit as everyone else.

## Infrastructure

- **HTTPS only:** a Google-managed certificate terminates TLS, and plain HTTP redirects to HTTPS.
- **Edge protection:** a Cloud Armor policy fronts the load balancer.
- **Secrets:** every secret lives in Secret Manager, never in the repo or an image.
- **Deploy identity:** GitHub Actions authenticate through Workload Identity Federation, so there are no long-lived service account keys.
- **Least privilege:** each Cloud Run service runs as its own service account with only the roles it needs.
- **Internal service:** the agent grants its invoke role only to the API's service account, which calls it with a Google-signed ID token; it is not publicly invocable.
- **Private dev host:** `dev.chat.lucek.ai` serves the candidate revisions behind Identity-Aware Proxy; only the owner account and the deploy service account hold the IAP accessor role, everyone else gets a 403.

## Supply chain

- **Pinned Actions:** every GitHub Action is pinned to a commit SHA.
- **Attestations:** each deploy publishes an SBOM and a build-provenance attestation for the api, web, and agent images.
- **Dependabot:** weekly dependency-update PRs.

## Repository

- **Branch protection:** `main` requires passing status checks (tests, e2e, and the security scans) and cannot be bypassed, including by admins.
- **CODEOWNERS:** changes request review from the repo owner.
- **Squash merges only:** each merge to `main` lands as a single commit.
