# Disable signup

Open or close new-user registration. Existing users are unaffected. Terraform owns the flag, so there is no drift and it can stay closed indefinitely.

## Run

Set `signup_open` in your local `infra/terraform.tfvars` (see the [example](../../infra/terraform.tfvars.example)) and apply:

```
signup_open = false   # true to reopen
```

```
cd infra && terraform apply
```

The apply rolls chat-api to a new revision with the flag set. Existing users can still sign in.

## Verify

A clean plan means the flag is applied:

```
cd infra && terraform plan
```

With signups closed, Google sign-in for a new account returns 403. A link request for a new address still returns 200, but sends no email. A link issued before you closed signups cannot create an account either.

## Notes

- This is a deliberate, durable toggle, which is why it is Terraform rather than a one-click workflow.
