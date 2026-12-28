# Abuse response

An [LB 429 spike](../monitoring.md) can mean abuse or a limit catching real traffic. Check the path first.

## Assess

Cloud Armor throttles each IP at the edge. The API also limits requests per instance. The remaining `/api/` paths share the 120/min limit.

| Path | Cloud Armor | API |
| --- | --- | --- |
| `POST /api/magic/request` | 5/min | 5/min per inbox |
| `/api/google` and `/api/refresh` | 10/min shared | — |
| `POST /api/conversations/{id}/messages` | 120/min shared with other API traffic | 20/min per user |
| `/api/account/export` | Same shared limit | 6/min per user |

Check the API request logs for the path and status. A 429 on a send can also mean the user has spent their [run budget](../security.md#application). Check the load balancer for requests denied before they reached the API.

## Block an IP

If the abuse is a handful of addresses, deny them at the edge:

```
gcloud compute security-policies rules create 100 \
  --security-policy=chat-api-policy \
  --action=deny-403 --src-ip-ranges=<IP-or-CIDR>
```

Remove it when the abuse stops:

```
gcloud compute security-policies rules delete 100 \
  --security-policy=chat-api-policy
```

## Escalate

- Account-creation abuse: [close signups](disable-signup.md).
- A broad flood you cannot pin to IPs: [full-kill](full-kill.md) denies all API traffic at the edge.

## Sign-in link abuse

The API skips disposable domains. Each link works once and expires after 15 minutes. The email limit and run budget group `+tag` aliases and Gmail dot variants together. If someone is still churning throwaway inboxes, [close signups](disable-signup.md).

## Incident lockdown

If you suspect a compromise rather than just load: [full-kill](full-kill.md), then [rotate the JWT key](rotate-jwt.md) if the signing key may be exposed.
