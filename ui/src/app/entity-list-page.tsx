import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import {
  buttonStyle,
  controlStyle,
  SelectField,
  TextField,
} from "../form-controls";
import { keepsNumbers, parseJson } from "../json";
import { EmptyState, ErrorState, LoadingState } from "../states";
import { BulkActions, titleOf } from "./bulk-actions";
import { getEntityMetadata, object } from "./data-api";
import {
  columnsFor,
  displayValue,
  type FilterOperator,
  filterableFields,
  filterObject,
  type ListFilter,
  OPERATOR_LABELS,
  parseListFilter,
  schemaFields,
  sortableFields,
  startFilter,
  validSort,
  valueType,
} from "./entity-list";
import { type AppRecord, type ListQuery, listRecords } from "./records-api";

export interface EntityListSearch {
  filter?: string;
  sort?: string;
  search?: string;
}

export function sanitizeEntitySearch(value: unknown): EntityListSearch {
  if (!value || typeof value !== "object" || Array.isArray(value)) return {};
  const search = value as Record<string, unknown>;
  return {
    ...(typeof search.filter === "string" && search.filter.length < 20_000
      ? { filter: search.filter }
      : {}),
    ...(typeof search.sort === "string" && search.sort.length < 100
      ? { sort: search.sort }
      : {}),
    ...(typeof search.search === "string" && search.search.length < 500
      ? { search: search.search }
      : {}),
  };
}

function parsedFilters(
  raw: string | undefined,
  metadata: Parameters<typeof parseListFilter>[1],
): ListFilter[] {
  if (!raw) return [];
  try {
    const json = raw.startsWith("list:") ? raw.slice(5) : raw;
    return parseListFilter(parseJson(json), metadata);
  } catch {
    return [];
  }
}

function encodeFilters(filters: ListFilter[]) {
  return `list:${JSON.stringify(filters)}`;
}

function queryFor(
  filters: ListFilter[],
  sort: string,
  search: string,
  expand: string[],
  cursor?: string,
): ListQuery {
  return {
    limit: 50,
    ...(filterObject(filters) ? { filter: filterObject(filters) } : {}),
    ...(sort && !search ? { sort } : {}),
    ...(search ? { search } : {}),
    ...(expand.length ? { expand } : {}),
    ...(cursor ? { cursor } : {}),
    ...(cursor ? {} : { count: true }),
  };
}

function numberProblem(text: string, type: string) {
  if (type === "integer")
    return /^-?(?:0|[1-9]\d*)$/.test(text) ? null : "Enter a whole number";
  return /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/.test(text)
    ? null
    : "Enter a number";
}

function cellValue(
  record: AppRecord,
  column: string,
  type: string | undefined,
) {
  const value =
    column === "updated_at" ? record.updated_at : record.data[column];
  if (
    typeof value === "string" &&
    type &&
    ["date", "date-time", "time"].includes(type)
  ) {
    const date = new Date(value);
    if (!Number.isNaN(date.getTime())) return date.toLocaleString();
  }
  return displayValue(value);
}

function relationText(
  expanded: unknown,
  titleField: string | null | undefined,
  value: unknown,
): string {
  const titleOf = (item: unknown) => {
    if (!object(item)) return null;
    const title =
      titleField && object(item.data) ? item.data[titleField] : undefined;
    return title === undefined || title === null || title === ""
      ? typeof item.id === "string"
        ? item.id
        : null
      : displayValue(title);
  };
  if (Array.isArray(expanded)) {
    const titles = expanded.flatMap((item) => titleOf(item) ?? []);
    if (titles.length) return titles.join(", ");
  }
  return titleOf(expanded) ?? displayValue(value);
}

/** Waits for a pause in typing, so each letter is not a request and a Back step. */
function SearchBox({
  value,
  onSearch,
}: {
  value: string;
  onSearch: (text: string) => void;
}) {
  const [text, setText] = useState(value);
  const send = useRef(onSearch);
  send.current = onSearch;
  const sent = useRef(value);
  useEffect(() => {
    // Back or a link changed the address: show its text.
    if (value !== sent.current) {
      sent.current = value;
      setText(value);
    }
  }, [value]);
  useEffect(() => {
    if (text === sent.current) return;
    const timer = setTimeout(() => {
      sent.current = text;
      send.current(text);
    }, 400);
    return () => clearTimeout(timer);
  }, [text]);
  return (
    <input
      aria-label="Search records"
      placeholder="Search"
      type="search"
      value={text}
      onChange={(event) => setText(event.target.value)}
      className={`${controlStyle} sm:max-w-64`}
    />
  );
}

export function EntityListPage({
  entity,
  searchParams,
  updateSearch,
  authDisabled = false,
}: {
  entity: string;
  searchParams: EntityListSearch;
  updateSearch: (next: EntityListSearch) => void;
  authDisabled?: boolean;
}) {
  const metadataQuery = useQuery({
    queryKey: ["app", "metadata", entity],
    queryFn: ({ signal }) =>
      getEntityMetadata(entity, { signal, authDisabled }),
  });
  const metadata = metadataQuery.data;
  const queryClient = useQueryClient();
  const [selected, setSelected] = useState<string[]>([]);
  const [announcement, setAnnouncement] = useState("");
  const relatedMetadata = useQueries({
    queries: (metadata?.relations ?? [])
      .filter((relation) => relation.accessible)
      .map((relation) => ({
        queryKey: ["app", "metadata", relation.entity],
        queryFn: ({ signal }: { signal: AbortSignal }) =>
          getEntityMetadata(relation.entity, { signal, authDisabled }),
      })),
  });
  const filters = metadata ? parsedFilters(searchParams.filter, metadata) : [];
  const sort = metadata ? validSort(searchParams.sort, metadata) : "";
  const search = metadata?.search.length ? (searchParams.search ?? "") : "";
  const [extraPages, setExtraPages] = useState<{
    key: string;
    items: AppRecord[];
    next: string;
  } | null>(null);
  const [pageError, setPageError] = useState<unknown>(null);
  const [loadingMore, setLoadingMore] = useState(false);
  const listKey = JSON.stringify([entity, filters, sort, search]);
  const liveKey = useRef(listKey);
  liveKey.current = listKey;
  const expandedFields =
    metadata?.relations
      .filter(
        (relation) =>
          relation.accessible && columnsFor(metadata).includes(relation.field),
      )
      // The server expands at most ten relations.
      .slice(0, 10)
      .map((relation) => relation.field) ?? [];
  const recordsQuery = useQuery({
    queryKey: ["app", "records", entity, listKey],
    queryFn: ({ signal }) =>
      listRecords(entity, queryFor(filters, sort, search, expandedFields), {
        signal,
        authDisabled,
      }),
    enabled: Boolean(metadata?.operations.includes("read")),
  });
  const page = recordsQuery.data;
  const loadedIds = [
    ...(page?.items ?? []),
    ...(extraPages?.key === listKey ? extraPages.items : []),
  ].map((record) => record.id);
  const loadedIdentity = JSON.stringify(loadedIds);
  useEffect(() => {
    setSelected((prior) => (listKey ? [] : prior));
  }, [listKey]);
  useEffect(() => {
    const ids = new Set(JSON.parse(loadedIdentity) as string[]);
    setSelected((prior) => prior.filter((id) => ids.has(id)));
  }, [loadedIdentity]);

  if (metadataQuery.isPending) return <LoadingState label="Loading entity…" />;
  if (metadataQuery.error)
    return (
      <ErrorState
        title="Could not load entity"
        error={metadataQuery.error}
        retry={() => void metadataQuery.refetch()}
      />
    );
  if (!metadata?.operations.includes("read"))
    return (
      <section className="rounded-lg border p-5">
        <h2 className="font-semibold">Read access required</h2>
        <p className="mt-1 text-sm text-muted-foreground">
          Your account cannot read records in this entity.
        </p>
      </section>
    );

  const columns = columnsFor(metadata);
  const filterable = filterableFields(metadata);
  const fields = schemaFields(metadata);
  const relatedTitleFields = new Map(
    metadata.relations
      .filter((relation) => relation.accessible)
      .map((relation, index) => [
        relation.field,
        relatedMetadata[index]?.data?.display.title,
      ]),
  );
  const addFilter = () => {
    const field = filterable[0];
    if (field)
      updateSearch({
        ...searchParams,
        filter: encodeFilters([...filters, startFilter(field)]),
      });
  };
  const changeFilter = (index: number, changed: ListFilter) => {
    const next = filters.map((filter, item) =>
      item === index ? changed : filter,
    );
    updateSearch({ ...searchParams, filter: encodeFilters(next) });
  };
  const removeFilter = (index: number) =>
    updateSearch({
      ...searchParams,
      filter: encodeFilters(filters.filter((_, item) => item !== index)),
    });
  const loadMore = async () => {
    if (!page?.next_cursor || loadingMore) return;
    const currentKey = listKey;
    setLoadingMore(true);
    setPageError(null);
    try {
      const activeCursor =
        extraPages?.key === currentKey ? extraPages.next : page.next_cursor;
      const next = await listRecords(
        entity,
        queryFor(filters, sort, search, expandedFields, activeCursor),
        { authDisabled },
      );
      if (currentKey !== liveKey.current) return;
      setExtraPages((prior) => ({
        key: currentKey,
        items: [
          ...(prior?.key === currentKey ? prior.items : []),
          ...next.items,
        ],
        next: next.next_cursor,
      }));
    } catch (error) {
      setPageError(error);
    } finally {
      setLoadingMore(false);
    }
  };
  // A record that changes while the pages load can appear in two of them.
  const newest = new Map<string, AppRecord>();
  for (const record of [
    ...(page?.items ?? []),
    ...(extraPages?.key === listKey ? extraPages.items : []),
  ]) {
    const prior = newest.get(record.id);
    if (!prior || prior.revision <= record.revision)
      newest.set(record.id, record);
  }
  const visibleRecords = [...newest.values()];
  const canBulk =
    metadata.operations.includes("update") ||
    metadata.operations.includes("delete");
  const allSelected =
    visibleRecords.length > 0 &&
    visibleRecords.every((record) => selected.includes(record.id));
  const someSelected = selected.length > 0 && !allSelected;
  const toggleAll = (checked: boolean) =>
    setSelected(checked ? visibleRecords.map((record) => record.id) : []);
  const relationByField = new Map(
    metadata.relations.map((relation) => [relation.field, relation]),
  );

  return (
    <section className="space-y-5">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="mr-auto text-xl font-semibold">
          {metadata.label || entity}
        </h2>
        {metadata.operations.includes("create") && (
          <a
            className={buttonStyle}
            href={`#/e/${encodeURIComponent(entity)}/new`}
          >
            New
          </a>
        )}
        {metadata.trash && metadata.operations.includes("restore") && (
          <a
            className={buttonStyle}
            href={`#/e/${encodeURIComponent(entity)}/trash`}
          >
            Trash
          </a>
        )}
        {metadata.search.length > 0 && (
          <SearchBox
            value={search}
            onSearch={(text) => updateSearch({ ...searchParams, search: text })}
          />
        )}
      </div>
      <div className="space-y-3 rounded-lg border bg-card p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-sm font-semibold">Filters</h3>
          <button
            type="button"
            className={buttonStyle}
            onClick={addFilter}
            disabled={!filterable.length}
          >
            Add filter
          </button>
        </div>
        {filters.map((filter, index) => {
          const field = filterable.find((item) => item.name === filter.field);
          if (!field) return null;
          const type = valueType(field);
          return (
            <div
              // biome-ignore lint/suspicious/noArrayIndexKey: Filter rows follow URL order and own no local state.
              key={`${index}-${filter.field}`}
              className="grid grid-cols-1 items-end gap-2 sm:grid-cols-[1fr_1fr_1fr_auto]"
            >
              <SelectField
                label="Field"
                value={filter.field}
                options={filterable.map((item) => item.name)}
                onChange={(name) => {
                  const next = filterable.find((item) => item.name === name);
                  if (next) changeFilter(index, startFilter(next));
                }}
              />
              <SelectField
                label="Operator"
                value={filter.op}
                options={field.operators}
                labels={OPERATOR_LABELS}
                onChange={(op) =>
                  changeFilter(index, {
                    ...startFilter(field, op as FilterOperator),
                    ...(filter.value !== undefined &&
                    op !== "set" &&
                    op !== "unset"
                      ? { value: filter.value }
                      : {}),
                  })
                }
              />
              {!["set", "unset"].includes(filter.op) &&
                (type === "boolean" ? (
                  <SelectField
                    label="Value"
                    value={String(filter.value ?? "false")}
                    options={["true", "false"]}
                    labels={{ true: "Yes", false: "No" }}
                    onChange={(value) =>
                      changeFilter(index, {
                        ...filter,
                        value: value === "true",
                      })
                    }
                  />
                ) : (
                  <TextField
                    label="Value"
                    value={
                      typeof filter.value === "string"
                        ? filter.value
                        : JSON.stringify(filter.value ?? "")
                    }
                    onCommit={(text) =>
                      changeFilter(index, {
                        ...filter,
                        value: type === "string" ? text : parseJson(text),
                      })
                    }
                    numeric={type !== "string"}
                    error={
                      type === "string"
                        ? undefined
                        : (text) => numberProblem(text, type)
                    }
                  />
                ))}
              <button
                type="button"
                className={buttonStyle}
                onClick={() => removeFilter(index)}
                aria-label={`Remove ${filter.field} filter`}
              >
                Remove
              </button>
            </div>
          );
        })}
        {search ? (
          <p className="text-xs text-muted-foreground">
            Search results are ordered by relevance.
          </p>
        ) : (
          <SelectField
            label="Sort"
            value={sort}
            options={[
              "",
              ...sortableFields(metadata).flatMap((name) => [name, `-${name}`]),
            ]}
            labels={Object.fromEntries([
              ["", "Default order"],
              ...sortableFields(metadata).flatMap((name) => {
                const label =
                  { created_at: "Created", updated_at: "Updated" }[name] ??
                  name;
                return [
                  [name, `${label}, ascending`],
                  [`-${name}`, `${label}, descending`],
                ];
              }),
            ])}
            onChange={(value) => updateSearch({ ...searchParams, sort: value })}
          />
        )}
      </div>
      {canBulk && selected.length > 0 && (
        <BulkActions
          entity={entity}
          metadata={metadata}
          records={visibleRecords}
          selected={selected}
          onClear={() => setSelected([])}
          authDisabled={authDisabled}
          reload={() => {
            setExtraPages(null);
            void recordsQuery.refetch();
          }}
          canUpdate={keepsNumbers && metadata.operations.includes("update")}
          canDelete={metadata.operations.includes("delete")}
          onSuccess={async (message) => {
            // The pages loaded by hand hold the old revisions.
            setExtraPages(null);
            void queryClient.invalidateQueries({
              queryKey: ["app", "record", entity],
            });
            await queryClient.invalidateQueries({
              queryKey: ["app", "records", entity],
            });
            setSelected([]);
            setAnnouncement(message);
          }}
        />
      )}
      <div className="sr-only" role="status" aria-live="polite">
        {announcement}
      </div>
      {recordsQuery.isPending ? (
        <LoadingState label="Loading records…" />
      ) : recordsQuery.error ? (
        <ErrorState
          title="Could not load records"
          error={recordsQuery.error}
          retry={() => void recordsQuery.refetch()}
        />
      ) : visibleRecords.length === 0 ? (
        <EmptyState
          title={
            filters.length || search ? "No matching records" : "No records"
          }
        />
      ) : (
        <>
          {page?.total !== undefined && (
            <p className="text-sm text-muted-foreground" role="status">
              {page.total} {page.total === 1 ? "record" : "records"}
            </p>
          )}
          <div className="overflow-x-auto rounded-lg border">
            <table className="w-full min-w-[36rem] border-collapse text-left text-sm">
              <thead className="bg-muted/50">
                <tr>
                  {canBulk && (
                    <th scope="col" className="px-3 py-2">
                      <input
                        type="checkbox"
                        aria-label="Select all loaded records"
                        checked={allSelected}
                        ref={(node) => {
                          if (node) node.indeterminate = someSelected;
                        }}
                        onChange={(event) => toggleAll(event.target.checked)}
                      />
                    </th>
                  )}
                  {columns.map((column) => (
                    <th
                      key={column}
                      scope="col"
                      className="px-3 py-2 font-medium"
                    >
                      {column === "updated_at" ? "Updated" : column}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {visibleRecords.map((record) => (
                  <tr key={record.id} className="border-t">
                    {canBulk && (
                      <td className="px-3 py-2">
                        <input
                          type="checkbox"
                          aria-label={`Select ${titleOf(record, metadata)}`}
                          checked={selected.includes(record.id)}
                          onChange={(event) =>
                            setSelected((prior) =>
                              event.target.checked
                                ? [...prior, record.id]
                                : prior.filter((id) => id !== record.id),
                            )
                          }
                        />
                      </td>
                    )}
                    {columns.map((column, i) => {
                      const fieldSchema = fields.find(
                        (field) => field.name === column,
                      )?.schema;
                      const format =
                        fieldSchema && typeof fieldSchema.format === "string"
                          ? fieldSchema.format
                          : column === "updated_at"
                            ? "date-time"
                            : undefined;
                      const value =
                        column === "updated_at"
                          ? record.updated_at
                          : record.data[column];
                      const relation = relationByField.get(column);
                      const content = relation
                        ? relationText(
                            record.expand?.[column],
                            relatedTitleFields.get(column),
                            value,
                          )
                        : cellValue(record, column, format);
                      return (
                        <td
                          key={column}
                          className="max-w-72 truncate px-3 py-2"
                        >
                          {i === 0 ? (
                            <Link
                              className="font-medium text-primary underline-offset-4 hover:underline"
                              to="/e/$entity/$id"
                              params={{ entity, id: record.id }}
                            >
                              {content}
                            </Link>
                          ) : (
                            content
                          )}
                        </td>
                      );
                    })}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {(extraPages?.key === listKey
            ? extraPages.next
            : page?.next_cursor) && (
            <button
              type="button"
              className={buttonStyle}
              disabled={loadingMore}
              onClick={() => void loadMore()}
            >
              {loadingMore ? "Loading…" : "Load more"}
            </button>
          )}
          {pageError && (
            <ErrorState
              title="Could not load more records"
              error={pageError}
              retry={() => void loadMore()}
            />
          )}
        </>
      )}
    </section>
  );
}
