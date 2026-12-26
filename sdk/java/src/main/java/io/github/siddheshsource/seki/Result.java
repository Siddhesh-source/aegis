package io.github.siddheshsource.seki;

/**
 * What became of one item of a batch.
 *
 * @param decision null if the item was a misuse
 * @param error null if there is a decision
 */
public record Result(Decision decision, SekiException error) {}
