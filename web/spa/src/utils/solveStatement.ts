// The solver already labels the paper. Keep the author's body, including any
// different heading and inline blanks, intact.
export function solveStatement(title: string, statement: string) {
  const heading = /^(?:[ \t]*\r?\n)* {0,3}#{1,6}[ \t]+([^\n]*)(?:\n|$)/.exec(statement);
  return heading && heading[1].trim() === title.trim() && !heading[1].includes('{{')
    ? statement.slice(heading[0].length) : statement;
}
