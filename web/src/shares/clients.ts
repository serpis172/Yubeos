/** "192.168.1.0/24, 10.0.0.5" (commas, semicolons or white space) → ["192.168.1.0/24", "10.0.0.5"], no duplicates. */
export function parseClients(text: string): string[] {
  return [...new Set(text.split(/[\s,;]+/).filter(Boolean))];
}
