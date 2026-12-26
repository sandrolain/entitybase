import type { AppConfig } from "./config";
import { usePublishPermission } from "./permissions";
import { EmptyState, ErrorState, LoadingState } from "./states";

export function EntityEditorPage({ config }: { config: AppConfig }) {
  const permission = usePublishPermission(config);
  if (permission.status === "pending")
    return <LoadingState label="Checking permissions…" />;
  if (permission.status === "error")
    return (
      <ErrorState
        title="Could not check your permissions"
        error={permission.error}
        retry={permission.retry}
      />
    );
  if (permission.status === "denied")
    return (
      <EmptyState
        title="Editing is not available"
        description="Editing is turned off on this server, or your account cannot publish definitions."
      />
    );
  return (
    <EmptyState
      title="The editor is not ready yet"
      description="Publish definitions with the CLI or the admin API for now."
    />
  );
}
