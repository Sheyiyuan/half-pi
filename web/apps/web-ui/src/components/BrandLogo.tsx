export function BrandLogo({ size = 28 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 64 64"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      aria-hidden="true"
      className="brand-mark"
    >
      <path d="M50 15.5 A24 24 0 0 1 15.5 50" stroke="currentColor" strokeWidth="5.2" strokeLinecap="round" />
      <circle cx="50" cy="15.5" r="3.4" fill="currentColor" />
      <path d="M13.5 23.5 C15 20 17.5 19 21 19 H40.5" stroke="currentColor" strokeWidth="5.2" strokeLinecap="round" strokeLinejoin="round" />
      <path d="M23.5 19.5 L20.5 39" stroke="currentColor" strokeWidth="5.2" strokeLinecap="round" />
      <path d="M34 19.5 V34 C34 37.5 36.2 39 39.5 39" stroke="currentColor" strokeWidth="5.2" strokeLinecap="round" />
    </svg>
  );
}
