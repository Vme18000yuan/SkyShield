"use client"

import ReactMarkdown, { type Components } from "react-markdown"
import remarkGfm from "remark-gfm"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { textRole } from "@/lib/typography"

const components: Components = {
  h1: ({ children }) => <h2 className={textRole.pageTitle}>{children}</h2>,
  h2: ({ children }) => <h3 className={textRole.sectionTitle}>{children}</h3>,
  h3: ({ children }) => <h4 className={textRole.sectionTitle}>{children}</h4>,
  h4: ({ children }) => <h5 className={textRole.sectionTitle}>{children}</h5>,
  h5: ({ children }) => <h6 className={textRole.sectionTitle}>{children}</h6>,
  h6: ({ children }) => <h6 className={textRole.sectionTitle}>{children}</h6>,
  ul: ({ children }) => <ul className="list-disc space-y-1 pl-6">{children}</ul>,
  ol: ({ children }) => <ol className="list-decimal space-y-1 pl-6">{children}</ol>,
  blockquote: ({ children }) => <blockquote className="border-l-2 border-border pl-4 text-muted-foreground">{children}</blockquote>,
  pre: ({ children }) => <pre className={`${textRole.code} overflow-auto rounded-md bg-muted p-3`}>{children}</pre>,
  code: ({ children }) => <code className={`${textRole.code} break-words`}>{children}</code>,
  a: ({ href, children }) => <a href={href} target="_blank" rel="noopener noreferrer" className="text-primary underline underline-offset-2">{children}</a>,
  table: ({ children }) => <Table>{children}</Table>,
  thead: ({ children }) => <TableHeader>{children}</TableHeader>,
  tbody: ({ children }) => <TableBody>{children}</TableBody>,
  tr: ({ children }) => <TableRow>{children}</TableRow>,
  th: ({ children }) => <TableHead>{children}</TableHead>,
  td: ({ children }) => <TableCell>{children}</TableCell>,
}

export function MarkdownPreview({ markdown }: { markdown: string }) {
  return <div className={`${textRole.body} min-w-0 space-y-3 break-words`}>
    <ReactMarkdown skipHtml remarkPlugins={[remarkGfm]} components={components}>{markdown}</ReactMarkdown>
  </div>
}
