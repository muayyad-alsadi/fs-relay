### Fixed

- A Mac mount now sends file open and rename options in the form the
  server expects. Before, the server could read a Mac option as a
  different one: for example, "create" as "truncate".
