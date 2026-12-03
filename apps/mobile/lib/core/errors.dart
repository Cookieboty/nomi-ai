/// A mobilecp.v1 error. [code] is one of the server codes (BAD_INPUT, UNAUTHORIZED, FORBIDDEN,
/// NOT_FOUND, UNAVAILABLE, INTERNAL) or a client-side one (UNREACHABLE, DISCONNECTED, TIMEOUT,
/// BAD_PAIR_LINK, PIN_MISMATCH, UNPAIRED). Messages never carry tokens, keys or link contents.
class RpcError implements Exception {
  RpcError(this.code, [this.message = '']);
  final String code;
  final String message;
  @override
  String toString() => message.isEmpty ? code : '$code: $message';
}
