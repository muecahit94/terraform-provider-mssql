---
page_title: "mssql_script Resource - terraform-provider-mssql"
subcategory: ""
description: |-
  Executes custom SQL scripts for create, read, update, and delete operations.
---

# mssql_script (Resource)

Executes custom SQL scripts. Useful for managing resources not covered by other resources.

## Example Usage

```hcl
resource "mssql_script" "example" {
  database_name = mssql_database.example.name
  
  create_script = <<-SQL
    CREATE TABLE dbo.example (
      id INT PRIMARY KEY IDENTITY(1,1),
      name NVARCHAR(100)
    )
  SQL
  
  read_script = <<-SQL
    SELECT 
      OBJECT_ID('dbo.example') as table_id,
      'example' as table_name
  SQL
  
  delete_script = <<-SQL
    DROP TABLE IF EXISTS dbo.example
  SQL
}
```

## Argument Reference

- `database_name` - (Optional) The database to execute scripts in.
- `create_script` - (Required) SQL script to execute on resource creation. Changing it forces replacement (`delete_script`, then `create_script`) unless `update_script` is set, in which case `update_script` runs in place.
- `read_script` - (Optional) SQL script to execute on resource read. Should return a single row (first row is used, columns become the `state` map, NULL becomes an empty string).
- `update_script` - (Optional) SQL script to execute on resource update. It also runs, instead of a replacement, when `create_script` changes or when `read_script` drifts from `state`.
- `delete_script` - (Required) SQL script to execute on resource deletion.
- `state` - (Optional, Computed) The desired result of `read_script`. Requires `read_script`. If `read_script` returns something different (including no row, which is an empty map), an in-place update is planned that runs `update_script`; without `update_script` the resource is replaced. After the update, `read_script` must return `state`, otherwise the apply fails. When not set, `state` is computed and informational only.

## Detecting drift

Set `state` to the expected `read_script` result and provide an `update_script` that brings the object back to that state:

```hcl
resource "mssql_script" "view" {
  database_name = "mydb"

  create_script = "CREATE OR ALTER VIEW dbo.active_users AS SELECT id FROM dbo.users WHERE active = 1"
  update_script = "CREATE OR ALTER VIEW dbo.active_users AS SELECT id FROM dbo.users WHERE active = 1"
  delete_script = "DROP VIEW IF EXISTS dbo.active_users"

  read_script = <<-SQL
    SELECT CASE WHEN OBJECT_DEFINITION(OBJECT_ID('dbo.active_users')) LIKE '%WHERE active = 1%' THEN 'ok' END AS definition_matches
  SQL

  state = {
    definition_matches = "ok"
  }
}
```

`create_script` and `update_script` must both leave `read_script` returning exactly `state`, otherwise the apply fails.

Cast `read_script` columns to `(n)varchar` when `state` is set, so decimal, GUID, binary and datetime values are compared as predictable strings.

Without an `update_script`, drift replaces the resource, which runs `delete_script` and then `create_script`.

If the view is dropped or altered outside Terraform, `terraform plan` shows an in-place update and `terraform apply` runs `update_script`.

## Attribute Reference

- `id` - Identifier of the script resource. Stable across in-place updates.
