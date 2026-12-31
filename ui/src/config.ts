export interface AppConfig {
  auth_disabled: boolean;
  writes?: boolean;
  issuer?: string;
  client_id?: string;
  authorization_url?: string;
  token_url?: string;
  scopes?: string[];
  audience?: string;
  audience_parameter?: "audience" | "resource" | "";
}

function requiredString(value: unknown, key: string): string {
  if (typeof value !== "string" || value.trim() === "") {
    throw new Error(`Invalid configuration: ${key} must be a non-empty string`);
  }
  return value;
}

export function validateConfig(value: unknown): AppConfig {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    throw new Error("Invalid configuration: expected an object");
  }
  const raw = value as Record<string, unknown>;
  if (typeof raw.auth_disabled !== "boolean") {
    throw new Error("Invalid configuration: auth_disabled must be a boolean");
  }
  const writes = raw.writes === true ? { writes: true } : {};
  if (raw.auth_disabled) return { auth_disabled: true, ...writes };

  const scopes = raw.scopes;
  if (
    !Array.isArray(scopes) ||
    scopes.some((scope) => typeof scope !== "string")
  ) {
    throw new Error(
      "Invalid configuration: scopes must be an array of strings",
    );
  }
  const audienceParameter = raw.audience_parameter;
  if (
    audienceParameter !== "audience" &&
    audienceParameter !== "resource" &&
    audienceParameter !== ""
  ) {
    throw new Error(
      "Invalid configuration: audience_parameter is not supported",
    );
  }
  return {
    auth_disabled: false,
    ...writes,
    issuer: requiredString(raw.issuer, "issuer"),
    client_id: requiredString(raw.client_id, "client_id"),
    authorization_url: requiredString(
      raw.authorization_url,
      "authorization_url",
    ),
    token_url: requiredString(raw.token_url, "token_url"),
    scopes,
    audience: typeof raw.audience === "string" ? raw.audience : "",
    audience_parameter: audienceParameter,
  };
}

export async function loadConfig(
  fetcher: typeof fetch = fetch,
): Promise<AppConfig> {
  const response = await fetcher("./config.json", {
    // A proxy in front of the console may sign people in with a cookie.
    credentials: "same-origin",
    redirect: "error",
    cache: "no-store",
  });
  if (!response.ok)
    throw new Error(`Could not load configuration (${response.status})`);
  return validateConfig(await response.json());
}
