/**
 * The JSON-LD block every page embeds. A crawler reads the visible text and
 * the structured data separately, and this is the second one.
 */
export function JsonLd({ data }: { data: Record<string, unknown> | Record<string, unknown>[] }) {
  return (
    <script
      type="application/ld+json"
      // The payload is built in this repository, not from user input.
      dangerouslySetInnerHTML={{ __html: JSON.stringify(data) }}
    />
  );
}
