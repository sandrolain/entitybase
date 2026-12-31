import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { controlStyle } from "../form-controls";
import { getEntityMetadata } from "./data-api";
import { getRecord, listRecords } from "./records-api";

export function RelationField({
  name,
  entity,
  accessible,
  value,
  many = false,
  authDisabled = false,
  onChange,
}: {
  name: string;
  entity: string;
  accessible: boolean;
  value: string | string[];
  many?: boolean;
  authDisabled?: boolean;
  onChange: (value: string | string[] | undefined) => void;
}) {
  const ids = many
    ? Array.isArray(value)
      ? value
      : []
    : typeof value === "string" && value
      ? [value]
      : [];
  // Titles are looked up only for the first ones, to limit the requests.
  const lookedUp = ids.slice(0, 20);
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const [debounced, setDebounced] = useState("");
  const [idInput, setIdInput] = useState("");
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(search), 250);
    return () => clearTimeout(timer);
  }, [search]);
  const target = useQuery({
    queryKey: ["app", "metadata", entity],
    queryFn: () => getEntityMetadata(entity, { authDisabled }),
    enabled: accessible && (open || ids.length > 0),
  });
  const query = useQuery({
    queryKey: ["app", "relation", entity, debounced, authDisabled],
    queryFn: ({ signal }) =>
      listRecords(
        entity,
        {
          limit: 20,
          ...(debounced && target.data?.search.length
            ? { search: debounced, match: "substring" as const }
            : {}),
        },
        { signal, authDisabled },
      ),
    enabled: accessible && open,
  });
  const records = useQuery({
    queryKey: ["app", "relation-selected", entity, lookedUp, authDisabled],
    queryFn: async () =>
      Promise.all(
        lookedUp.map(async (id) => {
          try {
            return await getRecord(entity, id, { authDisabled });
          } catch {
            return null;
          }
        }),
      ),
    enabled: accessible && ids.length > 0,
  });
  const titleOf = (record: { id: string; data: Record<string, unknown> }) => {
    const field = target.data?.display.title;
    const title =
      (field && record.data[field]) ?? record.data.title ?? record.data.name;
    return typeof title === "string" && title ? title : record.id;
  };
  const selected = ids.map((id) => {
    const record = records.data?.find((item) => item?.id === id);
    return { id, title: record ? titleOf(record) : id };
  });
  const add = (id: string) => {
    if (!id || ids.includes(id)) return;
    onChange(many ? [...ids, id] : id);
    setIdInput("");
  };
  const picker =
    accessible && open ? (
      <div className="space-y-2">
        {target.data?.search.length ? (
          <input
            className={controlStyle}
            aria-label={`Search ${name}`}
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder="Search records"
          />
        ) : (
          <div className="flex gap-2">
            <input
              className={controlStyle}
              aria-label={`${name} record ID`}
              value={idInput}
              onChange={(event) => setIdInput(event.target.value)}
              placeholder="Record ID"
            />
            <button
              type="button"
              className="rounded border px-3 text-sm"
              onClick={() => add(idInput)}
            >
              Add
            </button>
          </div>
        )}
        <select
          className={controlStyle}
          aria-label={`Add ${name}`}
          value=""
          onChange={(event) => add(event.target.value)}
        >
          <option value="">Choose a record</option>
          {query.data?.items
            .filter((record) => !ids.includes(record.id))
            .map((record) => (
              <option key={record.id} value={record.id}>
                {titleOf(record)}
              </option>
            ))}
        </select>
        {query.error && (
          <p role="alert" className="text-xs text-destructive">
            {query.error instanceof Error
              ? query.error.message
              : `Could not search ${entity}.`}
          </p>
        )}
      </div>
    ) : null;
  if (!accessible)
    return (
      <div className="space-y-2">
        <p className="text-xs font-medium text-muted-foreground">
          {name} · record ID{many ? "s" : ""}
        </p>
        {many ? (
          <>
            <textarea
              aria-label={name}
              className={controlStyle}
              value={ids.join("\n")}
              onChange={(event) =>
                onChange(
                  event.target.value ? event.target.value.split("\n") : [],
                )
              }
            />
            <p className="text-xs text-muted-foreground">
              One record ID per line.
            </p>
          </>
        ) : (
          <input
            aria-label={name}
            className={controlStyle}
            value={ids[0] ?? ""}
            onChange={(event) => onChange(event.target.value || undefined)}
          />
        )}
      </div>
    );
  return (
    <div className="space-y-2">
      <p className="text-xs font-medium text-muted-foreground">{name}</p>
      {selected.map(({ id, title }) => (
        <div
          key={id}
          className="flex items-center justify-between gap-2 rounded border px-3 py-2 text-sm"
        >
          <span>{title}</span>
          <button
            type="button"
            className="text-xs underline"
            aria-label={`Remove ${title}`}
            onClick={() => {
              const next = ids.filter((item) => item !== id);
              onChange(many ? next : undefined);
            }}
          >
            Remove
          </button>
        </div>
      ))}
      <button
        type="button"
        className="rounded border px-3 py-2 text-sm"
        onClick={() => setOpen((current) => !current)}
      >
        {open
          ? "Close picker"
          : many
            ? "Add record"
            : ids.length
              ? "Change record"
              : "Choose record"}
      </button>
      {picker}
    </div>
  );
}
