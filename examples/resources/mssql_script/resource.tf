resource "mssql_database" "example" {
  name = "example_db"
}

resource "mssql_script" "example" {
  database_name = mssql_database.example.name
  create_script = "CREATE TABLE example_table (id int)"
  delete_script = "DROP TABLE example_table"
}

# Detect and fix drift of a view: `state` is the expected read_script result,
# `update_script` is run in place when the view is changed or dropped out of band.
resource "mssql_script" "view" {
  database_name = mssql_database.example.name

  create_script = "CREATE OR ALTER VIEW dbo.example_view AS SELECT 1 AS id"
  update_script = "CREATE OR ALTER VIEW dbo.example_view AS SELECT 1 AS id"
  delete_script = "DROP VIEW IF EXISTS dbo.example_view"

  read_script = "SELECT CASE WHEN OBJECT_DEFINITION(OBJECT_ID('dbo.example_view')) LIKE '%SELECT 1 AS id%' THEN 'ok' END AS definition_matches"

  state = {
    definition_matches = "ok"
  }
}
