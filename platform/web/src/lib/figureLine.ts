/**
 * Lines that hold several figures joined by dots ("704 schools · 182 planned
 * · 522 not planned"), and captions that are one figure ("150",
 * "UGX 62,000"). Read as prose they run together, so the page draws the first
 * as separate facts with their figures in bold and the second at the end of
 * its row. Pure, so it is tested apart from the page; the phone app reads
 * them the same way (mobile/src/ui/page/figureFacts.ts).
 */
export type FigurePart = { readonly text: string; readonly figure: boolean };

/** The longest a fact may be: past it, the line is a sentence. */
const FACT_MAX_LENGTH = 48;

const FIGURE = /((?:\b[A-Z]{3} )?[−-]?\d[\d,.]*(?:\/\d+)?[%MKB]?(?![\w-]))/;

/** A name that ends in its number ("Program Lead 1"), which counts nothing. */
const NUMBERED_NAME = /^[A-Z].*\b[A-Z][a-z]+ \d{1,2}$/;

/** The line's facts, each split into words and figures, or null for prose. */
export function figureLine(text: string): FigurePart[][] | null {
  const facts = text.split(' · ').map((fact) => fact.trim()).filter(Boolean);
  if (facts.length < 3 || facts.some((fact) => fact.length > FACT_MAX_LENGTH)) return null;
  if (facts.filter((fact) => /\d/.test(fact)).length * 2 <= facts.length) return null;
  return facts.map((fact) =>
    NUMBERED_NAME.test(fact)
      ? [{ text: fact, figure: false }]
      : fact
      .split(FIGURE)
      .map((part, index) => ({ text: part, figure: index % 2 === 1 }))
      .filter((part) => part.text !== ''),
  );
}

/** True when a caption is a figure and nothing else. */
export function isFigure(caption: string): boolean {
  return /^(?:[A-Z]{3} )?[−-]?\d[\d,.]*[%MKB]?$/.test(caption.trim());
}
