import { type Ref, useEffect, useImperativeHandle, useRef } from "react";
import { JsonCode } from "./json-code";
import { linePosition } from "./json-problem";

const LINE_HEIGHT = 20;

export interface JsonEditorHandle {
  show(offset: number): void;
}

interface Props {
  ref?: Ref<JsonEditorHandle>;
  label: string;
  value: string;
  caret: number;
  /** Changes when the caret must be moved to the given position. */
  moves: number;
  invalid: boolean;
  describedBy: string;
  onChange: (text: string, caret: number, typing: boolean) => void;
  undo: () => void;
  redo: () => void;
}

/** A plain text area with transparent text over a colored copy of it. */
export function JsonEditor(props: Props) {
  const { value, caret, moves, undo, redo } = props;
  const frame = useRef<HTMLDivElement>(null);
  const area = useRef<HTMLTextAreaElement>(null);
  const position = useRef(caret);
  position.current = caret;

  useEffect(() => {
    if (moves > 0)
      area.current?.setSelectionRange(position.current, position.current);
  }, [moves]);

  // The menus of the browser undo through this event, without a key press.
  useEffect(() => {
    const element = area.current;
    const intercept = (event: InputEvent) => {
      if (event.inputType === "historyUndo") undo();
      else if (event.inputType === "historyRedo") redo();
      else return;
      event.preventDefault();
    };
    element?.addEventListener("beforeinput", intercept);
    return () => element?.removeEventListener("beforeinput", intercept);
  }, [undo, redo]);

  useImperativeHandle(props.ref, () => ({
    show(offset) {
      const element = area.current;
      if (!element || !frame.current) return;
      element.focus({ preventScroll: true });
      element.setSelectionRange(offset, offset + 1);
      const { line, column } = linePosition(element.value, offset);
      const { clientHeight, clientWidth } = frame.current;
      frame.current.scrollTop = line * LINE_HEIGHT - clientHeight / 2;
      // About 7 pixels for each character of the editor font.
      frame.current.scrollLeft = Math.max(0, column * 7 - clientWidth / 2);
    },
  }));

  const lines = value.split("\n").length;
  return (
    <div
      ref={frame}
      className={`grid max-h-[65vh] min-h-64 grid-cols-[auto_minmax(0,1fr)] overflow-auto rounded-lg border bg-card font-mono text-xs leading-5 focus-within:ring-2 focus-within:ring-ring ${props.invalid ? "border-destructive" : ""}`}
    >
      <pre
        aria-hidden="true"
        className="sticky left-0 z-10 select-none border-r bg-muted px-2 py-3 text-right text-muted-foreground"
      >
        {Array.from({ length: lines }, (_, index) => index + 1).join("\n")}
      </pre>
      <div className="grid min-w-max">
        {/* The added line gives a final line break its height. */}
        <pre
          aria-hidden="true"
          className="pointer-events-none p-3 [grid-area:1/1] forced-colors:invisible"
        >
          <JsonCode json={value} />
          {"\n"}
        </pre>
        <textarea
          ref={area}
          aria-label={props.label}
          aria-invalid={props.invalid}
          aria-describedby={props.describedBy}
          value={value}
          onChange={(event) => {
            const { inputType } = event.nativeEvent as InputEvent;
            props.onChange(
              event.target.value,
              event.target.selectionStart,
              inputType === "insertText" ||
                inputType === "deleteContentBackward",
            );
          }}
          onKeyDown={(event) => {
            if (!(event.metaKey || event.ctrlKey) || event.altKey) return;
            const key = event.key.toLowerCase();
            if (key === "z") (event.shiftKey ? redo : undo)();
            else if (key === "y" && event.ctrlKey) redo();
            else return;
            event.preventDefault();
          }}
          wrap="off"
          spellCheck={false}
          autoCapitalize="off"
          autoComplete="off"
          autoCorrect="off"
          className="size-full resize-none overflow-hidden whitespace-pre bg-transparent p-3 text-transparent caret-foreground outline-none [grid-area:1/1] selection:bg-primary/30 selection:text-transparent"
        />
      </div>
    </div>
  );
}
