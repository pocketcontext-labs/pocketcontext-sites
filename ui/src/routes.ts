export type AppRoute = "overview" | "inbox" | "site" | "connect";

export function parseRoute(hash: string): AppRoute {
  const clean = hash.replace(/^#\/?/, "").split("?")[0].trim().toLowerCase();
  switch (clean) {
    case "inbox":
      return "inbox";
    case "site":
    case "releases":
    case "media":
      return "site";
    case "connect":
    case "settings":
      return "connect";
    default:
      return "overview";
  }
}

export function routeToHash(route: AppRoute): string {
  switch (route) {
    case "inbox":
      return "#/inbox";
    case "site":
      return "#/site";
    case "connect":
      return "#/connect";
    default:
      return "#/";
  }
}
