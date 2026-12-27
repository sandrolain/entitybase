# Team tasks

Projects shared with members, and tasks that belong to a project. A task stores no list of people: its rules read the owner and the members from the related project (`project_id.members`). Deleting a project deletes its tasks.

[Start a server](../README.md#start-a-server) and set `API` first.

Publish both definitions as one change:

```bash
go run ./cmd/entitybase apply -f examples/team-tasks/entities
```

Create a project and a task in it:

```bash
export PROJECT=01980000-0000-7000-8000-000000000010
export TASK=01980000-0000-7000-8000-000000000011
curl -X PUT "$API/projects/$PROJECT" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"name":"Website","members":["luca"]}'
curl -X PUT "$API/tasks/$TASK" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"project_id\":\"$PROJECT\",\"title\":\"Write copy\",\"due_at\":\"2030-01-31T17:00:00Z\"}"
```

`members` holds token subjects, the `sub` claim. With a provider that uses opaque subjects, as Authelia does, put the subject found in the token instead of `luca`.

List the open tasks of the project, together with the project itself:

```bash
curl -G "$API/tasks" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  --data-urlencode "filter={\"and\":[{\"field\":\"project_id\",\"op\":\"eq\",\"value\":\"$PROJECT\"},{\"field\":\"status\",\"op\":\"eq\",\"value\":\"todo\"}]}" \
  --data-urlencode 'expand=project_id'
```

Delete the project. The task disappears with it, and its ID cannot be used again:

```bash
curl -X DELETE "$API/projects/$PROJECT" -H "Authorization: Bearer $ENTITYBASE_TOKEN"
curl "$API/tasks/$TASK" -H "Authorization: Bearer $ENTITYBASE_TOKEN"
```

Next: [related fields in rules](../../docs/rules.md#related-fields) and [list parameters](../../docs/api.md#list-parameters).
