# CalCard Frontend

Nuxt 4 web interface for the CalDAV/CardDAV server.

## Setup

Needs Node.js 26+ and pnpm.

1.  **Install dependencies**

    ```bash
    pnpm install
    ```

2.  **Environment Variables**
    Optional. `pnpm dev` talks to `http://localhost:8080` by default; to use another backend copy
    `.env.example` to `.env` and adjust `NUXT_PUBLIC_API_BASE_URL`. The value is baked in at build
    time; leave it unset for a build that the Go server serves itself (same origin).

3.  **Development**

    ```bash
    pnpm run dev
    ```

4.  **Typecheck and tests**

    ```bash
    pnpm nuxt typecheck && pnpm test
    ```

5.  **Build**

    ```bash
    pnpm generate   # static SPA in .output/public, as in the Docker image
    ```

## Technology Stack

- **Framework**: Nuxt 4 (Vue 3)
- **State Management**: Pinia
- **UI Components**: PrimeVue (Material Theme)
- **Styling**: Tailwind CSS
- **Icons**: PrimeIcons
- **Calendar**: FullCalendar
