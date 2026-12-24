const issuer = "https://auth.eb.localhost:8443";
const api = "https://api.eb.localhost:8443/api/v1/entities/note";
const clientId = "entitybase-spa";
const redirectUri = `${location.origin}/callback`;
let tokens;

const out = document.getElementById("out");
const log = (line) => { out.textContent += line + "\n"; };
const base64url = (bytes) =>
  btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
const random = (n = 32) => base64url(crypto.getRandomValues(new Uint8Array(n)));

async function login() {
  const verifier = random(48);
  const state = random();
  sessionStorage.setItem("pkce_verifier", verifier);
  sessionStorage.setItem("oidc_state", state);
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier));
  const url = new URL(`${issuer}/api/oidc/authorization`);
  url.search = new URLSearchParams({
    client_id: clientId,
    redirect_uri: redirectUri,
    response_type: "code",
    scope: "openid groups offline_access",
    audience: "entitybase",
    state,
    code_challenge: base64url(new Uint8Array(digest)),
    code_challenge_method: "S256",
  });
  location.assign(url);
}

async function requestTokens(params) {
  const response = await fetch(`${issuer}/api/oidc/token`, {
    method: "POST",
    body: new URLSearchParams({ client_id: clientId, ...params }),
  });
  if (!response.ok) throw new Error(`token endpoint: ${response.status}`);
  tokens = await response.json();
  for (const id of ["refresh", "create", "list"]) document.getElementById(id).disabled = false;
}

async function finishLogin() {
  const query = new URLSearchParams(location.search);
  const verifier = sessionStorage.getItem("pkce_verifier");
  const state = sessionStorage.getItem("oidc_state");
  sessionStorage.removeItem("pkce_verifier");
  sessionStorage.removeItem("oidc_state");
  history.replaceState(null, "", "/");
  if (query.get("error")) throw new Error(`login: ${query.get("error")}`);
  if (!state || query.get("state") !== state) throw new Error("stato OIDC non valido");
  await requestTokens({
    grant_type: "authorization_code",
    code: query.get("code"),
    redirect_uri: redirectUri,
    code_verifier: verifier,
  });
  log("accesso eseguito");
}

async function refresh() {
  await requestTokens({ grant_type: "refresh_token", refresh_token: tokens.refresh_token });
  log("token rinnovato");
}

async function call(method, body) {
  const headers = { Authorization: `Bearer ${tokens.access_token}` };
  if (body) headers["Content-Type"] = "application/json";
  const response = await fetch(api, { method, headers, body });
  log(`${method} ${response.status} ${await response.text()}`);
}

const actions = {
  login,
  refresh,
  create: () => call("POST", JSON.stringify({ text: `nota ${new Date().toISOString()}` })),
  list: () => call("GET"),
};
for (const [id, action] of Object.entries(actions)) {
  document.getElementById(id).addEventListener("click", () => action().catch((e) => log(e.message)));
}
if (location.pathname === "/callback") finishLogin().catch((e) => log(e.message));
