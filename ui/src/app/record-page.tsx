export function RecordPage({ entity, id }: { entity: string; id: string }) {
  return (
    <section className="space-y-2">
      <h2 className="text-xl font-semibold">{entity} record</h2>
      <p className="text-sm text-muted-foreground">
        Record {id} details will appear here.
      </p>
    </section>
  );
}
