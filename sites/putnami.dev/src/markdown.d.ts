/**
 * A Markdown file imported as its text, as the blog imports its posts:
 * `import post from '../../../blog/<slug>.md' with { type: 'text' }`.
 */
declare module '*.md' {
  const content: string;
  export default content;
}
