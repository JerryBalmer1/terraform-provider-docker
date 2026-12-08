resource "docker_container" "db" {
  name  = "db"
  image = "postgres:17"

  # The postgres image starts a temporary server on the unix socket to
  # initialise, stops it, then starts the real one. Checking over TCP only
  # succeeds for the real server, and wait holds the create until the
  # container is healthy, so the after_create action never runs in that gap.
  healthcheck {
    test           = ["CMD-SHELL", "pg_isready -h 127.0.0.1 -U postgres"]
    interval       = "5s"
    timeout        = "3s"
    start_period   = "10s"
    start_interval = "1s"
    retries        = 5
  }
  wait         = true
  wait_timeout = "2m"

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.docker_exec.migrate]
    }
  }
}

# Runs after the container is created or updated; fails the apply when the
# command exits non-zero. Run it on demand with:
#   terraform apply -invoke=action.docker_exec.migrate
action "docker_exec" "migrate" {
  config {
    container_id = docker_container.db.id
    command      = ["psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1"]
    # The SQL script on standard input (`docker exec -i`); psql reads it to
    # end of file. stdin shows in plan output (action arguments cannot be
    # sensitive): pass a secret with stdin_path instead, a local file read at
    # invoke time, e.g. stdin_path = "${path.module}/secret.sql".
    stdin   = <<-EOT
      CREATE TABLE IF NOT EXISTS t (id int);
      INSERT INTO t VALUES (1);
    EOT
    env     = { PGCONNECT_TIMEOUT = "5" }
    user    = "postgres"
    workdir = "/tmp"
    timeout = "2m"
    # A TTY with a fixed size (height, width) for tools that format to it;
    # stdout and stderr then arrive merged in stdout. Not together with stdin.
    # tty          = true
    # console_size = [40, 160]
    # stdout, stderr and the exec inspect (exit_code, pid, ...) as JSON.
    result_path = "${path.module}/out/migrate.json"
  }
}
