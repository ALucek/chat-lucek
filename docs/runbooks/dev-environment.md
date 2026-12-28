# Dev environment

`dev.chat.lucek.ai` serves the `cand`-tagged Cloud Run revisions through the same load balancer as production, behind Identity-Aware Proxy.

## Access

Browsing prompts a Google login. Only principals with `roles/iap.httpsResourceAccessor` on the candidate backends get in (the `owner_email` account and the deploy service account); everyone else gets a 403. CI reaches it with an OIDC token minted for the deploy service account, audience set to the IAP OAuth client ID.

## What it serves

Each service has its own `cand` revision. If a change is missing, check the [deploy queue](../deployment.md#deploy-to-dev) and the last push to `main` that touched that service. A failed check can leave dev behind `main`. If verification fails after the tag moves, fix forward before promoting.

## Release to prod

Production is promoted from dev every two hours by [promote.yml](../../.github/workflows/promote.yml), and on demand: dispatch it from the Actions tab to release the current dev snapshot immediately. A promotion flips production traffic to the revisions dev is serving, across all three services, and is a no-op when dev already matches prod. To ship one service straight to prod outside the train, use [manual deploy](manual-deploy.md). To undo a bad release, [roll back](rollback.md).

## Agent

The agent is not served on the dev host; it is internal, called by the api. On dev-host requests the api routes to the candidate agent revision and traces the run to the `chat-lucek-dev` LangSmith project, keeping dev traffic off the prod evaluators and alerts. It is checked two ways when it deploys: its `/healthz` startup probe, and the api's `/agentz` endpoint (dev host only), which drives a canned round-trip to the candidate agent. The same `/agentz` check re-runs at promotion, catching external drift such as an expired model key, so a broken agent is caught before it serves a user. Chatting on the dev host exercises the candidate agent end to end before promotion.

## Reset the dev host

To point the dev host back at the current serving revision without a redeploy (for example, to clear a broken candidate), move the `cand` tag onto the serving revision:

```
gcloud run services update-traffic chat-api --region us-central1 \
  --update-tags cand=$(gcloud run services describe chat-api --region us-central1 \
  --format='value(status.traffic[0].revisionName)')
```

Repeat for `chat-web`. This only moves the `cand` tag; it never shifts production traffic.

## Notes

- IAP needs its service agent provisioned once (`gcloud beta services identity create --service=iap.googleapis.com`); see [deployment](../deployment.md).
- The dev host and production share one load balancer and Cloud Armor policy; each host has its own managed certificate.
