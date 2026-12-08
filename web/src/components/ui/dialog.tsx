import * as DialogPrimitive from "@radix-ui/react-dialog"
import { X } from "lucide-react"
import type { ComponentProps } from "react"
import { cn } from "@/lib/utils"

export const Dialog = DialogPrimitive.Root
export const DialogTrigger = DialogPrimitive.Trigger
export const DialogClose = DialogPrimitive.Close

export function DialogContent({ className, children, ...props }: ComponentProps<typeof DialogPrimitive.Content>) {
  return <DialogPrimitive.Portal>
    <DialogPrimitive.Overlay className="dialog-overlay fixed inset-0 z-50 bg-black/75 backdrop-blur-sm" />
    <DialogPrimitive.Content className={cn("dialog-content fixed left-1/2 top-1/2 z-50 grid w-[calc(100%-2rem)] max-w-md -translate-x-1/2 -translate-y-1/2 gap-5 border-2 bg-card p-6 text-card-foreground shadow-2xl", className)} {...props}>
      {children}
      <DialogPrimitive.Close className="dialog-close absolute right-3 top-3 inline-flex size-8 items-center justify-center border-2 border-current bg-background" aria-label="Close dialog"><X className="size-4" /></DialogPrimitive.Close>
    </DialogPrimitive.Content>
  </DialogPrimitive.Portal>
}

export function DialogHeader({ className, ...props }: ComponentProps<"div">) { return <div className={cn("grid gap-2 pr-8", className)} {...props} /> }
export const DialogTitle = DialogPrimitive.Title
export const DialogDescription = DialogPrimitive.Description
