/**
 * The status text of an HTTP status, as `getHttpStatusText` of
 * `@putnami/runtime` names it, for the client bundles.
 *
 * Client code does not import `@putnami/runtime`: its error barrel, the
 * exception classes among them, has top-level effects the bundler keeps in
 * every bundle that reaches the import. This table holds the runtime's
 * entries, and a test keeps it equal to the runtime's. It is a plain literal
 * read by one function, so a bundle that never calls {@link httpStatusText}
 * drops it.
 */
const STATUS_TEXT: Readonly<Record<number, string>> = {
  100: 'Continue',
  101: 'Switching Protocols',
  102: 'Processing',
  103: 'Earlyhints',
  200: 'Ok',
  201: 'Created',
  202: 'Accepted',
  203: 'Non Authoritative Information',
  204: 'No Content',
  205: 'Reset Content',
  206: 'Partial Content',
  300: 'Ambiguous',
  301: 'Moved Permanently',
  302: 'Found',
  303: 'See Other',
  304: 'Not Modified',
  307: 'Temporary Redirect',
  308: 'Permanent Redirect',
  400: 'Bad Request',
  401: 'Unauthorized',
  402: 'Payment Required',
  403: 'Forbidden',
  404: 'Not Found',
  405: 'Method Not Allowed',
  406: 'Not Acceptable',
  407: 'Proxy Authentication Required',
  408: 'Request Timeout',
  409: 'Conflict',
  410: 'Gone',
  411: 'Length Required',
  412: 'Precondition Failed',
  413: 'Payload Too Large',
  414: 'Uri Too Long',
  415: 'Unsupported Media Type',
  416: 'Requested Range Not Satisfiable',
  417: 'Expectation Failed',
  418: 'I Am A Teapot',
  421: 'Misdirected',
  422: 'Unprocessable Entity',
  424: 'Failed Dependency',
  428: 'Precondition Required',
  429: 'Too Many Requests',
  500: 'Internal Server Error',
  501: 'Not Implemented',
  502: 'Bad Gateway',
  503: 'Service Unavailable',
  504: 'Gateway Timeout',
  505: 'Http Version Not Supported',
};

/** The status text of `status`, or `undefined` for a status the table does not name. */
export function httpStatusText(status: number): string | undefined {
  return STATUS_TEXT[status];
}
