import type { EntityMetadata, RecordPermissions } from "./data-api";
import { FilesPanel } from "./files-panel";
import { SecretsPanel } from "./secrets-panel";

export function RecordExtras(props: {
  entity: string;
  id: string;
  metadata: EntityMetadata;
  permissions: RecordPermissions;
  revision: number;
  onChanged: () => void;
  authDisabled: boolean;
}) {
  return (
    <div className="space-y-5">
      {props.metadata.files.length > 0 && (
        <FilesPanel
          entity={props.entity}
          id={props.id}
          metadata={props.metadata}
          canUpdate={props.permissions.operations.update}
          revision={props.revision}
          onChanged={props.onChanged}
          authDisabled={props.authDisabled}
        />
      )}
      {props.metadata.secrets.length > 0 && (
        <SecretsPanel
          entity={props.entity}
          id={props.id}
          metadata={props.metadata}
          canUpdate={props.permissions.operations.update}
          canReveal={props.permissions.operations.reveal}
          revision={props.revision}
          onChanged={props.onChanged}
          authDisabled={props.authDisabled}
        />
      )}
    </div>
  );
}
