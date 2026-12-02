import pg from "pg";

// Fixed UUIDs so devops drill tests are self-describing.
export const U1 = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11";
export const U2 = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a22";
export const SERVICE_ACCOUNT_ID = "00000000-0000-4000-a000-000000000001";
export const CAFE_A = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a44";
export const CHECKIN_A1 = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a55";

export async function seedBaseData(dbClient: pg.Client): Promise<void> {
  await dbClient.query(
    `insert into profiles (id, display_name) values ($1, 'u1'), ($2, 'u2'), ($3, 'CafeMood')`,
    [U1, U2, SERVICE_ACCOUNT_ID],
  );
  await dbClient.query(
    `insert into cafes (id, name, location, city, created_by, tz)
     values ($1, 'Seed Cafe', ST_SetSRID(ST_MakePoint(103.8, 1.35), 4326)::geography,
             'singapore', $2, 'Asia/Singapore')`,
    [CAFE_A, U1],
  );
  await dbClient.query(
    `insert into checkins (id, cafe_id, user_id, is_creation, scores)
     values ($1, $2, $3, true, '{"wifi": 80}'::jsonb)`,
    [CHECKIN_A1, CAFE_A, U1],
  );
}
