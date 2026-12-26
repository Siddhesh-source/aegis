package io.github.siddheshsource.seki;

/** A misuse: asking again changes nothing. */
public final class SekiException extends RuntimeException {
  private static final long serialVersionUID = 1;
  private final String code;

  SekiException(String code, String message) {
    super(message);
    this.code = code;
  }

  /** INVALID_REQUEST, UNAUTHENTICATED, FORBIDDEN or REQUEST_ID_CONFLICT. */
  public String code() {
    return code;
  }
}
