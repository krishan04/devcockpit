import React from "react";

export type ButtonVariant = "primary" | "secondary" | "ghost" | "danger" | "toggle";
export type ButtonSize = "sm" | "md" | "lg";

export interface ButtonProps extends React.ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  pressed?: boolean;
  icon?: React.ReactNode;
}

export function Button({
  variant = "secondary",
  size = "md",
  pressed,
  icon,
  children,
  className = "",
  type = "button",
  ...rest
}: ButtonProps) {
  const classes = [
    "dc-btn",
    `dc-btn-${variant}`,
    `dc-btn-${size}`,
    className,
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <button
      type={type}
      className={classes}
      aria-pressed={variant === "toggle" ? Boolean(pressed) : undefined}
      {...rest}
    >
      {icon}
      {children}
    </button>
  );
}

export interface IconButtonProps extends React.ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: "sm" | "md";
  pressed?: boolean;
  "aria-label": string;
}

export function IconButton({
  variant = "ghost",
  size = "md",
  pressed,
  children,
  className = "",
  type = "button",
  ...rest
}: IconButtonProps) {
  const classes = [
    "dc-btn",
    `dc-btn-${variant}`,
    `dc-btn-icon-${size}`,
    className,
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <button
      type={type}
      className={classes}
      aria-pressed={variant === "toggle" ? Boolean(pressed) : undefined}
      {...rest}
    >
      {children}
    </button>
  );
}

export interface SegmentedOption<T extends string> {
  value: T;
  label: string;
  count?: number;
  icon?: React.ReactNode;
  disabled?: boolean;
}

export interface SegmentedControlProps<T extends string> {
  options: SegmentedOption<T>[];
  value: T;
  onChange: (value: T) => void;
  "aria-label": string;
}

export function SegmentedControl<T extends string>({
  options,
  value,
  onChange,
  "aria-label": ariaLabel,
}: SegmentedControlProps<T>) {
  return (
    <div className="dc-segmented" role="tablist" aria-label={ariaLabel}>
      {options.map((opt) => {
        const selected = opt.value === value;
        return (
          <button
            key={opt.value}
            type="button"
            role="tab"
            aria-selected={selected}
            disabled={opt.disabled}
            onClick={() => onChange(opt.value)}
            className="dc-segmented-item"
          >
            {opt.icon}
            <span>{opt.label}</span>
            {opt.count !== undefined && (
              <span className="dc-segmented-count">{opt.count}</span>
            )}
          </button>
        );
      })}
    </div>
  );
}

export interface KeycapProps extends React.ButtonHTMLAttributes<HTMLButtonElement> {
  pressed?: boolean;
}

export function Keycap({
  pressed,
  children,
  className = "",
  type = "button",
  ...rest
}: KeycapProps) {
  return (
    <button
      type={type}
      className={`dc-keycap ${className}`.trim()}
      aria-pressed={pressed !== undefined ? pressed : undefined}
      {...rest}
    >
      {children}
    </button>
  );
}
