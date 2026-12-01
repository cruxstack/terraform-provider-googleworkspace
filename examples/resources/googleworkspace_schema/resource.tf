resource "googleworkspace_schema" "employment" {
  schema_name  = "employment"
  display_name = "Employment"

  fields {
    field_name   = "employee_id"
    field_type   = "STRING"
    display_name = "Employee ID"
  }

  fields {
    field_name       = "cost_center"
    field_type       = "INT64"
    read_access_type = "ADMINS_AND_SELF"

    numeric_indexing_spec {
      min_value = 1000
      max_value = 9999
    }
  }

  lifecycle {
    prevent_destroy = true
  }
}
