import { figureLine } from '@/lib/figureLine';

/** Several figures on a line, each a fact of its own; any other text as it is. */
export function FigureLine({ text }: { text: string }) {
  const facts = figureLine(text);
  if (!facts) return <>{text}</>;
  return (
    <span data-figure-line="" className="edify-cell-row !inline-flex flex-wrap !items-baseline gap-x-5 gap-y-1">
      {facts.map((fact, index) => (
        <span key={index} className="whitespace-nowrap">
          {index > 0 ? <span className="sr-only">{' · '}</span> : null}
          {fact.map((part, at) => (part.figure ? <strong key={at} className="font-bold tabular-nums">{part.text}</strong> : part.text))}
        </span>
      ))}
    </span>
  );
}
