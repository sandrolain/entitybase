export function EntityPage({ entity }: { entity: string }) {
  return (
    <section className="space-y-2">
      <h2 className="text-xl font-semibold">{entity}</h2>
      <p className="text-sm text-muted-foreground">
        Entity details will appear here.
      </p>
    </section>
  );
}
