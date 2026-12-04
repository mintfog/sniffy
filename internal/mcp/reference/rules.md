# Rewrite rules

Rewrite rules handle edits that are the same every time: routing an API to a local service, adding a header, or returning test data. A rule combines matching conditions with actions, and when traffic matches, Sniffy runs the actions in order.

For conditional logic, signature calculations, or state shared across requests, use [JavaScript plugins](https://gosniffy.com/en/docs/plugins/).

Rules are stored in `rules.json` in the configuration directory and shared by headless mode and the desktop app.

## Editing a rule

Open the **Rewrite Rules** screen (`Alt+K`) and click "New Rule". A rule has three parts:

### Basic Info

| Field     | Meaning                                                     |
| --------- | ----------------------------------------------------------- |
| Rule name | Shown in the list, and written into block and mock messages |
| Note      | Optional description                                        |
| Priority  | Lower numbers run first when several rules match            |
| Tags      | Optional; filter, toggle and export rules as a group        |
| Enable    | Disabled rules are skipped without affecting the others     |

### Match Conditions

Choose whether multiple conditions combine as **Match all conditions (AND)** or **Match any condition (OR)**. A rule with no conditions matches all traffic.

### Actions

When the rule matches, its actions run in list order; drag them to reorder. **Block request** and **Replace response (mock)** short-circuit: once either runs, the rest of this rule's actions and all lower-priority rules are skipped.

## Condition reference

The table lists every condition type supported by rule files and the management API, and indicates which are available in the desktop editor.

| Type              | Value it reads                                     | In the UI |
| ----------------- | -------------------------------------------------- | --------- |
| `url`             | The full URL                                       | ✅        |
| `url_host`        | Host, including port                               | ✅        |
| `url_path`        | Path                                               | ✅        |
| `url_query`       | Raw query string, without the `?`                  | ✅        |
| `method`          | Request method                                     | ✅        |
| `scheme`          | `http` / `https`                                   |           |
| `request_header`  | A request header's value; the name goes in `headerName` | ✅   |
| `user_agent`      | The `User-Agent` request header                    |           |
| `content_type`    | The response's `Content-Type`; before the response phase, the request's |  |
| `response_status` | Response status code                               | ✅        |
| `response_header` | A response header's value; the name goes in `headerName` |     |

`response_status` and `response_header` have values only during the response phase and do not match during the request phase. Use conditions available in the request phase for request edits.

### Operators

| Operator                      | Meaning                                        |
| ----------------------------- | ---------------------------------------------- |
| `equals` / `not_equals`       | Equal / not equal                              |
| `contains` / `not_contains`   | Contains / does not contain                    |
| `starts_with` / `ends_with`   | Prefix / suffix                                |
| `regex` / `not_regex`         | Regular expression match / non-match (Go RE2)  |
| `is_empty` / `not_empty`      | Empty / non-empty                              |
| `exists` / `not_exists`       | Field has a value / has none                   |
| `greater_than` / `less_than`  | Numeric comparison; no match if either side won't parse |
| `between`                     | Numeric range, upper bound in `value2`, inclusive |
| `in_list` / `not_in_list`     | In a comma-separated list / not in it          |

Two modifiers:

- **`caseSensitive`** — off by default. For `regex`, turning it off prefixes the pattern with `(?i)`.
- **`negate`** — inverts the result of the whole condition, stacking with the operator's own negated forms.

## Action reference

### Request phase

| Action                | Parameters                                       | Effect                                     |
| --------------------- | ------------------------------------------------ | ------------------------------------------ |
| `block`               | `statusCode` (default 403), `message`             | Return an error response, skip upstream    |
| `auto_respond`        | `response.{status,headers,contentType,body}`      | Return a constructed response, skip upstream (mock) |
| `redirect`            | `url`                                             | Send the request somewhere else            |
| `modify_url`          | `urlPattern`, `replacement`                       | Regex replacement on the URL               |
| `modify_method`       | `newMethod`                                       | Change the request method                  |
| `modify_headers`      | see below                                         | Add, change, or remove request headers     |
| `modify_body`         | `bodyPattern`, `bodyReplacement`                  | Regex matching and replacement in the request body |
| `replace_body`        | `body`, `contentType`                             | Replace the request body wholesale         |
| `delay`               | `milliseconds`                                    | Wait before continuing, capped at 60000    |

A `redirect` replaces only the parts its target spells out. A target of just `scheme://host` keeps the original path and query; a target with a path replaces the path, and the query is replaced only if the target includes one. Targets without a scheme (`localhost:3000`) inherit the original request's scheme.

### Response phase

| Action                    | Parameters                                          | Effect                  |
| ------------------------- | --------------------------------------------------- | ----------------------- |
| `modify_status`           | `statusCode`                                        | Change the status code  |
| `modify_response_headers` | see below                                           | Add, change, or remove response headers |
| `modify_response_body`    | `responseBodyPattern`, `responseBodyReplacement`    | Regex replacement in the response body |

### Body regex replacement

`modify_body` and `modify_response_body` use Go/RE2 regex and replace all matches. Enter the pattern directly, without `/…/` delimiters. Use `(?i)` for case-insensitive matching and `(?s)` to let `.` match newlines. Lookaround and backreferences within the pattern are unsupported. Empty or invalid patterns skip replacement.

Escape regex metacharacters when matching literal text. To match `a.b`, enter `a\.b` in the input. In JSON, escape the backslash as well: `"a\\.b"`.

In replacement values, `${1}` references the first capture group and `${name}` references a named group. Use `$$` for a literal `$`. An empty replacement deletes all matches. This action changes `price=12.00` to `$12.99`:

```json
{
  "type": "modify_response_body",
  "parameters": {
    "responseBodyPattern": "price=(?P<amount>\\d+)\\.00",
    "responseBodyReplacement": "$$${amount}.99"
  }
}
```

Body replacement supports ordinary requests and responses, including empty bodies. Requests composed in SSE mode also support replacement. Streaming responses (such as SSE and gRPC), passthrough responses (such as large files and media), and bidirectional gRPC request bodies do not support whole-body replacement.

### Header action parameters

The following two formats are supported and can be combined in one action:

```json
{
  "type": "modify_headers",
  "parameters": {
    "name": "X-Debug",
    "value": "1"
  }
}
```

```json
{
  "type": "modify_headers",
  "parameters": {
    "headers": {
      "add": { "X-Trace-Id": "abc123" },
      "modify": { "Accept": "application/json" },
      "remove": ["Cookie", "If-None-Match"]
    }
  }
}
```

Response header actions use `responseHeaders` as the structured key; everything else is the same. Header names are normalized to `Header-Case`.

Setting the `Host` request header also updates the Host value sent by Sniffy.

## Examples

### Point an API at a local server

```json
{
  "name": "API to localhost",
  "enabled": true,
  "priority": 10,
  "logicOperator": "AND",
  "conditions": [
    { "type": "url_host", "operator": "equals", "value": "api.example.com" }
  ],
  "actions": [
    { "type": "redirect", "parameters": { "url": "http://localhost:3000" } }
  ]
}
```

Only the host changes; path and query are preserved.

### Return mock data

```json
{
  "name": "Mock the profile endpoint",
  "enabled": true,
  "priority": 10,
  "logicOperator": "AND",
  "conditions": [
    { "type": "url_path", "operator": "equals", "value": "/api/profile" }
  ],
  "actions": [
    {
      "type": "auto_respond",
      "parameters": {
        "response": {
          "status": 200,
          "contentType": "application/json",
          "body": "{\"name\":\"Sniffy\",\"plan\":\"pro\"}"
        }
      }
    }
  ]
}
```

### Reproduce a server failure

```json
{
  "name": "Payments return 500",
  "enabled": true,
  "priority": 5,
  "logicOperator": "AND",
  "conditions": [
    { "type": "url_path", "operator": "starts_with", "value": "/api/pay" }
  ],
  "actions": [
    { "type": "delay", "parameters": { "milliseconds": 3000 } },
    { "type": "modify_status", "parameters": { "statusCode": 500 } }
  ]
}
```

The delay runs in the request phase and the status change in the response phase, so one rule can hold both; each takes effect in its own phase.

### Block analytics and ad hosts

```json
{
  "name": "Block analytics",
  "enabled": true,
  "priority": 1,
  "logicOperator": "OR",
  "conditions": [
    { "type": "url_host", "operator": "ends_with", "value": "analytics.example.com" },
    { "type": "url_host", "operator": "ends_with", "value": "ads.example.net" }
  ],
  "actions": [
    { "type": "block", "parameters": { "statusCode": 204 } }
  ]
}
```

## Sharing rules

You can pack rules up for someone else and import rules others share with you. Use the **Import and export** menu above the rule list, or choose **Export rule…** from a rule's context menu.

### Export

Export the rules in the current list (filtered by a tag, that's the group), or a single rule. Before exporting, Sniffy checks the rules for tokens, passwords, cookies and other secrets and clears them in the export by default; you can keep any of them one by one. It also warns you ahead of time about rules the recipient's Sniffy would reject, such as a rule with no conditions.

The export comes in two forms with the same content:

- **File**: saved as `.sniffy-rules.json`
- **Share code**: text starting with `sniffy-rules:v1:` that you can paste straight into a chat message

### Import

Choose a file, or paste a share code or the file's content, then preview before importing. The preview lists what each rule does, highest impact first:

| Impact | Actions | Meaning |
| --- | --- | --- |
| High | Redirect, rewrite URL | Requests go to the new address along with their cookies and auth headers; the preview shows the target host |
| High | Mock response, rewrite response body | In a web page this can run any script |
| Medium | Rewrite response headers | Can set cookies or drop security headers such as CSP |
| Medium | Rewrite request headers, body or method | Changes the requests that go out |
| Low | Change status, block, delay | Doesn't change content |

Rules whose conditions don't limit the site are marked as possibly matching every site; rules you already have are marked **Already present** and left unchecked; rules with mistakes show why and can't be imported.

**Imported rules start disabled.** Check what each one does, then enable the ones you want in the list. Their source shows as imported and they carry a tag with the rule pack's name, so you can filter them by **Imported** or by tag in the sidebar.

### Managing a group of rules with tags

Type a tag under the rule's **Tags** and press Enter; separate several with commas. The sidebar filters by tag, and once a group is filtered the **Import and export** menu can enable, disable or delete the whole group.

## Evaluation order

For each request passing through:

1. All **enabled** rules are taken in ascending priority order.
2. Each rule's conditions are evaluated; on a match, its actions run in order.
3. `block` or `auto_respond` short-circuits immediately; no further actions or rules run.

Rules and plugins run in the same processing pipeline. Reloading plugins does not affect configured rules.

## Managing rules over the API

```bash
# List rules
curl http://127.0.0.1:8888/api/intercept/rules \
  -H "Authorization: Bearer $SNIFFY_API_TOKEN"

# Create a rule
curl -X POST http://127.0.0.1:8888/api/intercept/rules \
  -H "Authorization: Bearer $SNIFFY_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d @rule.json

# Enable or disable one
curl -X POST http://127.0.0.1:8888/api/intercept/rules/{id}/toggle \
  -H "Authorization: Bearer $SNIFFY_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"enabled": false}'
```

See the [Management API reference](https://gosniffy.com/en/docs/api/rules/) for all endpoints.
