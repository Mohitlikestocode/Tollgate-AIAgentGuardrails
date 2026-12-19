# Terraform

`modules/azure` describes Tollgate's control plane on Azure: Container Apps, Postgres Flexible Server and an Entra ID app
registration with the four roles. `envs/azure-demo` is an example that uses it.

**It has only been validated, never planned or applied.** `terraform validate` checks that the files are consistent. It
does not contact Azure and costs nothing:

```sh
cd deploy/terraform/envs/azure-demo
terraform init -backend=false
terraform validate
```

`terraform plan` needs a signed-in Azure subscription (free to run). `terraform apply` creates resources that can cost
money once free allowances end, the database especially.

Before an apply would work, these are still needed:

- Images in a registry Azure can read.
- The two database roles, `tollgate_app` and `tollgate_relay`, created on the server with the passwords from the
  outputs. `deploy/compose/initdb` shows the SQL.

Not included: the gateway (it runs next to the agents), the ML services, and private networking.
