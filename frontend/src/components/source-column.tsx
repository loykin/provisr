import type { DataGridColumnDef } from '@loykin/gridkit'
import { Badge } from '@/components/ui/badge'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'

/** Marks the entries of the main config file, which the server refuses to change. */
export function sourceColumn<T extends { provisioned?: boolean }>(): DataGridColumnDef<T> {
  return {
    id: 'source',
    accessorFn: (row) => (row.provisioned ? 'config file' : ''),
    header: 'Source',
    cell: ({ row }) => row.original.provisioned ? (
      <Tooltip>
        <TooltipTrigger render={<Badge variant="outline" className="text-muted-foreground">config file</Badge>} />
        <TooltipContent>Defined in the main config file, so it can only be changed there.</TooltipContent>
      </Tooltip>
    ) : <span className="text-muted-foreground">-</span>,
    size: 110,
    meta: { cellOverflow: 'visible' },
  }
}
