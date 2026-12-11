import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createRef, useState } from "react";
import { expect, test, vi } from "vitest";
import { Badge, badgeVariants } from "@/components/ui/badge";
import { Button, buttonVariants } from "@/components/ui/button";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetTitle, SheetTrigger } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";

test("Button applies variants, preserves native props and can render through a child", async () => {
  const user = userEvent.setup();
  const activate = vi.fn();
  render(<>
    <Button variant="primary" size="lg" onClick={activate}>Save</Button>
    <Button variant="destructive" disabled>Delete</Button>
    <Button asChild variant="outline"><a href="#details">Details</a></Button>
  </>);
  const save = screen.getByRole("button", { name: "Save" });
  expect(save).toHaveAttribute("type", "button");
  expect(save).toHaveClass(
    "relative", "outline-none", "focus-visible:z-10", "focus-visible:outline-none",
    "bg-primary", "min-h-11", "tabular-nums", "max-md:min-w-11",
  );
  await user.click(save);
  expect(activate).toHaveBeenCalledOnce();
  const remove = screen.getByRole("button", { name: "Delete" });
  expect(remove).toBeDisabled();
  expect(remove).toHaveClass("text-destructive");
  const link = screen.getByRole("link", { name: "Details" });
  expect(link).toHaveAttribute("href", "#details");
  expect(link).toHaveClass("border-hp-border-strong");
  expect(buttonVariants({ variant: "default", size: "icon-sm" })).toContain("bg-card");
});

test("Button and TabsTrigger elevate focus-visible z-index above adjacent hovered siblings while preserving explicit absolute positioning", () => {
  render(<>
    <Button className="absolute end-0.5">Floating</Button>
    <Tabs defaultValue="first" orientation="vertical">
      <TabsList aria-label="Categories">
        <TabsTrigger value="first">First</TabsTrigger>
        <TabsTrigger value="second">Second</TabsTrigger>
      </TabsList>
      <TabsContent value="first">Panel</TabsContent>
    </Tabs>
  </>);
  const floating = screen.getByRole("button", { name: "Floating" });
  expect(floating).toHaveClass("absolute", "focus-visible:z-10", "outline-none", "focus-visible:outline-none");
  expect(floating).not.toHaveClass("relative");

  const firstTab = screen.getByRole("tab", { name: "First" });
  expect(firstTab).toHaveClass(
    "relative", "outline-none", "focus-visible:z-10",
    "focus-visible:outline-none", "focus-visible:shadow-[var(--hp-focus-ring)]",
  );
  expect(screen.getByRole("tabpanel", { name: "First" })).toHaveClass("outline-none", "focus-visible:outline-none");
});

test("Input and Textarea forward refs and retain native editable and readonly behavior", async () => {
  const user = userEvent.setup();
  const input = createRef<HTMLInputElement>();
  const textarea = createRef<HTMLTextAreaElement>();
  render(<>
    <Input ref={input} aria-label="Name" aria-invalid defaultValue="Half" />
    <Textarea ref={textarea} aria-label="Notes" defaultValue="Pi" readOnly />
    <Textarea aria-label="Unavailable" disabled />
  </>);
  const name = screen.getByRole("textbox", { name: "Name" });
  const notes = screen.getByRole("textbox", { name: "Notes" });
  expect(input.current).toBe(name);
  expect(textarea.current).toBe(notes);
  expect(name).toHaveClass("border-hp-border-strong", "aria-invalid:border-destructive");
  expect(notes).toHaveClass("bg-hp-canvas", "read-only:bg-muted");
  await user.type(name, "-Pi");
  await user.type(notes, " blocked");
  expect(name).toHaveValue("Half-Pi");
  expect(notes).toHaveValue("Pi");
  expect(screen.getByRole("textbox", { name: "Unavailable" })).toBeDisabled();
});

test("Badge uses semantic status colors and tabular numerals", () => {
  render(<Badge variant="warning" className="px-2" aria-label="Pending count">12</Badge>);
  expect(screen.getByLabelText("Pending count")).toHaveClass("bg-hp-warning-soft", "text-hp-warning", "tabular-nums", "px-2");
  expect(badgeVariants({ variant: "success" })).toContain("text-hp-success");
});

test("Dialog opens from a trigger, names and describes its surface, and closes by button or Escape", async () => {
  const user = userEvent.setup();
  render(<Dialog>
    <DialogTrigger asChild><Button>Open dialog</Button></DialogTrigger>
    <DialogContent>
      <DialogTitle>Settings</DialogTitle>
      <DialogDescription>Change a preference.</DialogDescription>
      <Button>First action</Button>
      <DialogClose asChild><Button data-initial-focus>Done</Button></DialogClose>
    </DialogContent>
  </Dialog>);
  const trigger = screen.getByRole("button", { name: "Open dialog" });
  await user.click(trigger);
  const dialog = screen.getByRole("dialog", { name: "Settings" });
  expect(dialog).toHaveAccessibleDescription("Change a preference.");
  const done = within(dialog).getByRole("button", { name: "Done" });
  expect(done).toHaveFocus();
  await user.click(done);
  expect(dialog).not.toBeInTheDocument();
  await waitFor(() => expect(trigger).toHaveFocus());
  await user.keyboard("{Enter}");
  expect(screen.getByRole("dialog", { name: "Settings" })).toBeVisible();
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  await waitFor(() => expect(trigger).toHaveFocus());
});

test.each([
  ["Dialog", Dialog, DialogContent],
  ["Sheet", Sheet, SheetContent],
] as const)("%s restores focus after conditional unmount without a Radix trigger", async (_name, Root, Content) => {
  const user = userEvent.setup();
  function Fixture() {
    const [open, setOpen] = useState(false);
    return <>
      <Button onClick={() => setOpen(true)}>Launch</Button>
      {open && <Root open onOpenChange={setOpen}>
        <Content aria-label="Standalone">
          <Input aria-label="Initial field" data-initial-focus />
        </Content>
      </Root>}
    </>;
  }
  render(<Fixture />);
  const launch = screen.getByRole("button", { name: "Launch" });
  await user.click(launch);
  const dialog = screen.getByRole("dialog", { name: "Standalone" });
  expect(within(dialog).getByRole("textbox", { name: "Initial field" })).toHaveFocus();
  await user.keyboard("{Escape}");
  expect(dialog).not.toBeInTheDocument();
  await waitFor(() => expect(launch).toHaveFocus());
});

test("Dialog honors a custom close autofocus handler", async () => {
  const user = userEvent.setup();
  const next = createRef<HTMLButtonElement>();
  const onCloseAutoFocus = vi.fn((event: Event) => {
    event.preventDefault();
    next.current?.focus();
  });
  render(<>
    <Button ref={next}>Next</Button>
    <Dialog>
      <DialogTrigger>Open</DialogTrigger>
      <DialogContent aria-label="Custom focus" onCloseAutoFocus={onCloseAutoFocus}><Button>Inside</Button></DialogContent>
    </Dialog>
  </>);
  await user.click(screen.getByRole("button", { name: "Open" }));
  await user.keyboard("{Escape}");
  await waitFor(() => expect(next.current).toHaveFocus());
  expect(onCloseAutoFocus).toHaveBeenCalledOnce();
});

test.each([
  ["right", "border-s"],
  ["left", "border-e"],
  ["bottom", "rounded-t-xl"],
  ["top", "rounded-b-xl"],
  ["full", "inset-0"],
] as const)("Sheet places %s content and restores focus on Escape", async (side, placement) => {
  const user = userEvent.setup();
  render(<Sheet>
    <SheetTrigger>Open sheet</SheetTrigger>
    <SheetContent side={side}>
      <SheetTitle>Sheet title</SheetTitle>
      <Button>First action</Button>
      <Button data-initial-focus>Second action</Button>
    </SheetContent>
  </Sheet>);
  const trigger = screen.getByRole("button", { name: "Open sheet" });
  await user.click(trigger);
  const sheet = screen.getByRole("dialog", { name: "Sheet title" });
  expect(sheet).toHaveAttribute("data-side", side);
  expect(sheet).toHaveClass(placement);
  expect(within(sheet).getByRole("button", { name: "Second action" })).toHaveFocus();
  await user.keyboard("{Escape}");
  expect(sheet).not.toBeInTheDocument();
  await waitFor(() => expect(trigger).toHaveFocus());
});

test("Tabs support ArrowRight navigation and switch the visible panel", async () => {
  const user = userEvent.setup();
  render(<Tabs defaultValue="chat">
    <TabsList aria-label="Workspace">
      <TabsTrigger value="chat">Chat</TabsTrigger>
      <TabsTrigger value="work">Work</TabsTrigger>
    </TabsList>
    <TabsContent value="chat">Chat panel</TabsContent>
    <TabsContent value="work">Work panel</TabsContent>
  </Tabs>);
  await user.tab();
  expect(screen.getByRole("tab", { name: "Chat" })).toHaveFocus();
  expect(screen.getByRole("tabpanel", { name: "Chat" })).toHaveTextContent("Chat panel");
  await user.keyboard("{ArrowRight}");
  const work = screen.getByRole("tab", { name: "Work", selected: true });
  expect(work).toHaveFocus();
  expect(screen.getByRole("tabpanel", { name: "Work" })).toHaveTextContent("Work panel");
  expect(screen.queryByRole("tabpanel", { name: "Chat" })).not.toBeInTheDocument();
});

test("Select opens its options and updates the displayed value", async () => {
  const user = userEvent.setup();
  const change = vi.fn();
  render(<Select onValueChange={change}>
    <SelectTrigger aria-label="Device"><SelectValue placeholder="Choose a device" /></SelectTrigger>
    <SelectContent>
      <SelectGroup>
        <SelectLabel>Online</SelectLabel>
        <SelectItem value="alpha">Alpha</SelectItem>
        <SelectItem value="beta">Beta</SelectItem>
      </SelectGroup>
    </SelectContent>
  </Select>);
  const trigger = screen.getByRole("combobox", { name: "Device" });
  await user.click(trigger);
  expect(screen.getByRole("listbox")).toBeVisible();
  await user.click(screen.getByRole("option", { name: "Beta" }));
  expect(change).toHaveBeenCalledExactlyOnceWith("beta");
  expect(trigger).toHaveTextContent("Beta");
  expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
});

test("Popover opens and dismisses on outside click", async () => {
  const user = userEvent.setup();
  render(<>
    <Button>Outside</Button>
    <Popover>
      <PopoverTrigger asChild><Button>Show popover</Button></PopoverTrigger>
      <PopoverContent aria-label="More information"><Button>Popover action</Button></PopoverContent>
    </Popover>
  </>);
  const trigger = screen.getByRole("button", { name: "Show popover" });
  await user.click(trigger);
  expect(screen.getByRole("dialog", { name: "More information" })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Outside" }));
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});

test("DropdownMenu opens from the keyboard and selects an item", async () => {
  const user = userEvent.setup();
  const select = vi.fn();
  render(<DropdownMenu>
    <DropdownMenuTrigger asChild><Button>Actions</Button></DropdownMenuTrigger>
    <DropdownMenuContent>
      <DropdownMenuGroup>
        <DropdownMenuItem onSelect={select}>Rename</DropdownMenuItem>
        <DropdownMenuItem disabled>Archive</DropdownMenuItem>
      </DropdownMenuGroup>
    </DropdownMenuContent>
  </DropdownMenu>);
  await user.tab();
  await user.keyboard("{ArrowDown}");
  expect(screen.getByRole("menu")).toBeVisible();
  expect(screen.getByRole("menuitem", { name: "Rename" })).toHaveFocus();
  expect(screen.getByRole("menuitem", { name: "Archive" })).toHaveAttribute("aria-disabled", "true");
  await user.keyboard("{Enter}");
  expect(select).toHaveBeenCalledOnce();
  expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Actions" })).toHaveFocus();
});

test("Switch exposes and toggles aria-checked with keyboard and pointer", async () => {
  const user = userEvent.setup();
  const change = vi.fn();
  render(<Switch aria-label="Notifications" onCheckedChange={change} />);
  const toggle = screen.getByRole("switch", { name: "Notifications", checked: false });
  await user.tab();
  await user.keyboard(" ");
  expect(toggle).toHaveAttribute("aria-checked", "true");
  await user.click(toggle);
  expect(toggle).toHaveAttribute("aria-checked", "false");
  expect(change.mock.calls).toEqual([[true], [false]]);
});

test("Tooltip describes a focused trigger and dismisses on Escape", async () => {
  const user = userEvent.setup();
  render(<TooltipProvider delayDuration={0}>
    <Tooltip>
      <TooltipTrigger asChild><Button>Copy</Button></TooltipTrigger>
      <TooltipContent>Copy report ID</TooltipContent>
    </Tooltip>
  </TooltipProvider>);
  await user.tab();
  expect(await screen.findByRole("tooltip")).toHaveTextContent("Copy report ID");
  expect(screen.getByRole("button", { name: "Copy" })).toHaveAccessibleDescription("Copy report ID");
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();
});
